//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// parseFocusSupportsCGOParity extracts the language list from the
// supports_cgo_parity() case pattern in the focus-targets runner script.
func parseFocusSupportsCGOParity(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("docker", "run_grammargen_focus_targets.sh"))
	if err != nil {
		t.Fatalf("read focus runner: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	inFunc := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "supports_cgo_parity()") {
			inFunc = true
			continue
		}
		if inFunc && strings.Contains(trimmed, "return 0") && strings.Contains(trimmed, "|") {
			pattern := strings.TrimSpace(strings.TrimSuffix(trimmed, "return 0 ;;"))
			pattern = strings.TrimSpace(strings.TrimSuffix(pattern, ")"))
			var out []string
			for _, name := range strings.Split(pattern, "|") {
				name = strings.TrimSpace(name)
				if name != "" {
					out = append(out, name)
				}
			}
			if len(out) == 0 {
				t.Fatal("supports_cgo_parity pattern parsed empty")
			}
			return out
		}
	}
	t.Fatal("supports_cgo_parity case pattern not found in focus runner")
	return nil
}

func parseFocusDefaultLangs(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("docker", "run_grammargen_focus_targets.sh"))
	if err != nil {
		t.Fatalf("read focus runner: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "LANGS_CSV=") {
			val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "LANGS_CSV=")), "\"")
			var out []string
			for _, name := range strings.Split(val, ",") {
				name = strings.TrimSpace(name)
				if name != "" {
					out = append(out, name)
				}
			}
			return out
		}
	}
	t.Fatal("LANGS_CSV default not found in focus runner")
	return nil
}

// TestGrammargenFocusSupportsCgoParityHasFloors is the 2032-1 regression
// test: every language the focus runner wires for direct C parity (explicit
// --langs runs) and every such language in the default lane must have an
// approved floor entry, otherwise the run fails by construction.
func TestGrammargenFocusSupportsCgoParityHasFloors(t *testing.T) {
	floors, found, err := loadGrammargenCGOFloors(defaultGrammargenCGOFloorsPath())
	if err != nil {
		t.Fatalf("load floors: %v", err)
	}
	if !found {
		t.Fatal("checked-in floors file not found")
	}
	supports := parseFocusSupportsCGOParity(t)
	supportSet := map[string]bool{}
	for _, name := range supports {
		supportSet[name] = true
		if _, err := requireGrammargenCGOFloor(floors, found, name); err != nil {
			t.Errorf("supports_cgo_parity language %q has no valid floor: %v", name, err)
		}
	}
	defaults := parseFocusDefaultLangs(t)
	for _, name := range defaults {
		if supportSet[name] {
			if _, err := requireGrammargenCGOFloor(floors, found, name); err != nil {
				t.Errorf("default focus language %q (cgo-wired) has no valid floor: %v", name, err)
			}
		}
	}
	// FU-043: css belongs in the default lane for its real-corpus run,
	// but stays out of supports_cgo_parity (no cgo floor).
	foundCSS := false
	for _, name := range defaults {
		if name == "css" {
			foundCSS = true
		}
	}
	if !foundCSS {
		t.Error("css missing from default LANGS_CSV in focus runner (FU-043)")
	}
	if supportSet["css"] {
		t.Error("css must stay out of supports_cgo_parity (real-corpus only)")
	}
}

// TestGrammargenImportConcretePathOutsideConfiguredRoot is the 2032-3
// regression test: the locked-C callers' shared path
// (importLockedParityRepoGrammar, FU-040) resolves and verifies a concrete
// repo dir and reads its grammar.json directly, even when
// GTS_GRAMMARGEN_CGO_ROOT points at a different root.
func TestGrammargenImportConcretePathOutsideConfiguredRoot(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	repoB := filepath.Join(rootB, "css")
	initPinnedTestRepo(t, repoB)
	grammarJSON := `{"name":"concrete_css","rules":{"source_file":{"type":"BLANK"}}}` + "\n"
	dirB := filepath.Join(repoB, "src")
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "grammar.json"), []byte(grammarJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	runPinnedTestGit(t, repoB, "add", "src/grammar.json")
	runPinnedTestGit(t, repoB, "commit", "-m", "grammar")
	head := strings.TrimSpace(runPinnedTestGit(t, repoB, "rev-parse", "HEAD"))
	t.Setenv(parityRepoRootEnv, rootB)
	t.Setenv(grammargenCGORootEnv, rootA)
	entry := parityLockEntry{Name: "css", RepoURL: "https://github.com/tree-sitter/tree-sitter-css.git", Commit: head}
	gram, ok, err := importLockedParityRepoGrammar(entry)
	if err != nil {
		t.Fatalf("import locked grammar outside configured root: %v", err)
	}
	if !ok {
		t.Fatal("importLockedParityRepoGrammar did not resolve the concrete repo")
	}
	if gram.Name != "concrete_css" {
		t.Fatalf("grammar name = %q, want concrete_css", gram.Name)
	}
}

// TestGrammargenImportRelativeParityRepoRootNoDoubleJoin is the FU-040
// regression: a relative GTS_PARITY_REPO_ROOT (./seed) must not be joined
// twice. It exercises importLockedParityRepoGrammar, the exact function
// the locked-C callers use, so a configured-root join would fail here.
func TestGrammargenImportRelativeParityRepoRootNoDoubleJoin(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "seed", "css")
	initPinnedTestRepo(t, repoDir)
	grammarDir := filepath.Join(repoDir, "src")
	if err := os.MkdirAll(grammarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"seed_marker_css","rules":{"source_file":{"type":"BLANK"}}}` + "\n"
	if err := os.WriteFile(filepath.Join(grammarDir, "grammar.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	runPinnedTestGit(t, repoDir, "add", "src/grammar.json")
	runPinnedTestGit(t, repoDir, "commit", "-m", "grammar")
	head := strings.TrimSpace(runPinnedTestGit(t, repoDir, "rev-parse", "HEAD"))
	t.Chdir(dir)
	t.Setenv(parityRepoRootEnv, "./seed")
	t.Setenv(grammargenCGORootEnv, filepath.Join(dir, "unused-configured-root"))
	entry := parityLockEntry{Name: "css", RepoURL: "https://github.com/tree-sitter/tree-sitter-css.git", Commit: head}
	grammar, ok, err := importLockedParityRepoGrammar(entry)
	if err != nil {
		t.Fatalf("import via relative parity root: %v", err)
	}
	if !ok {
		t.Fatal("importLockedParityRepoGrammar did not resolve ./seed/css")
	}
	if grammar.Name != "seed_marker_css" {
		t.Fatalf("grammar name = %q, want seed_marker_css", grammar.Name)
	}
}

// TestLockedCParityTestsImportThroughVerifiedPath is the MINOR 3
// regression: the three locked-C callers must import their grammar
// through importLockedParityRepoGrammar, which verifies the pinned
// repo, not through the configured-root importers. A caller that went
// back to a configured-root importer could read the same seeded file
// in CI while skipping verifyPinnedRepo.
func TestLockedCParityTestsImportThroughVerifiedPath(t *testing.T) {
	// Source-reading tests in this package (for example
	// TestParityIncrementalD8WiringSource) read sibling files by name:
	// go test runs with the package folder as the working directory.
	for _, name := range []string{
		"css_immediate_parity_test.go",
		"hcl_splat_parity_test.go",
		"parity_generated_go_supertype_test.go",
	} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := checkLockedCParityVerifiedImport(name, src); err != nil {
			t.Errorf("%s does not import through the verified path: %v", name, err)
		}
	}
}

// checkLockedCParityVerifiedImport requires src to call
// importLockedParityRepoGrammar at least once and to call neither
// importGrammargenSource nor importGrammargenSourceFile nor
// importGrammargenSourceAtRoot.
func checkLockedCParityVerifiedImport(filename string, src []byte) error {
	file, err := parser.ParseFile(token.NewFileSet(), filename, src, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", filename, err)
	}
	foundVerified := false
	forbidden := ""
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if !ok {
			return true
		}
		switch ident.Name {
		case "importLockedParityRepoGrammar":
			foundVerified = true
		case "importGrammargenSource", "importGrammargenSourceFile", "importGrammargenSourceAtRoot":
			if forbidden == "" {
				forbidden = ident.Name
			}
		}
		return true
	})
	if forbidden != "" {
		return fmt.Errorf("calls %s, want importLockedParityRepoGrammar only", forbidden)
	}
	if !foundVerified {
		return fmt.Errorf("does not call importLockedParityRepoGrammar")
	}
	return nil
}

// TestLockedCParityVerifiedImportCheckerSelfTest proves
// checkLockedCParityVerifiedImport accepts a source that calls only
// importLockedParityRepoGrammar and rejects one that calls the
// configured-root importGrammargenSource, the direct-file
// importGrammargenSourceFile, or importGrammargenSourceAtRoot instead.
func TestLockedCParityVerifiedImportCheckerSelfTest(t *testing.T) {
	accepted := "package p\nfunc f() { _, _, _ = importLockedParityRepoGrammar(entry) }\n"
	if err := checkLockedCParityVerifiedImport("accepted.go", []byte(accepted)); err != nil {
		t.Fatalf("verified-path source rejected: %v", err)
	}
	rejected := "package p\nfunc f() { _ = importGrammargenSource(\"css\") }\n"
	err := checkLockedCParityVerifiedImport("rejected.go", []byte(rejected))
	if err == nil {
		t.Fatal("configured-root source accepted, want error")
	}
	if !strings.Contains(err.Error(), "importGrammargenSource") {
		t.Fatalf("rejected source error = %v, want it to name importGrammargenSource", err)
	}
	rejectedFile := "package p\nfunc f() { _ = importGrammargenSourceFile(path) }\n"
	if err := checkLockedCParityVerifiedImport("rejected_file.go", []byte(rejectedFile)); err == nil {
		t.Fatal("direct-file source accepted, want error")
	}
	rejectedAtRoot := "package p\nfunc f() { _, _, _ = importLockedParityRepoGrammar(entry); _, _ = importGrammargenSourceAtRoot(g, root) }\n"
	if err := checkLockedCParityVerifiedImport("rejected_at_root.go", []byte(rejectedAtRoot)); err == nil {
		t.Fatal("verified-plus-at-root source accepted, want error")
	}
}

// TestGrammargenCGODefaultAndUpdateTargetPlanning is the 2032-1 planner
// regression test: a default gate run plans only floored grammars, an
// explicit run keeps its targets, and a ratchet update without explicit
// langs errors before generation.
func TestGrammargenCGODefaultAndUpdateTargetPlanning(t *testing.T) {
	valid := grammargenCGOFloorEntry{Eligible: 20, NoError: 20, TreeParity: 20}
	floors := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": valid}}

	selected, requested, explicit, skipped, err := planGrammargenCGOTargets(nil, floors, true, false)
	if err != nil {
		t.Fatalf("default gate planning: %v", err)
	}
	if explicit {
		t.Fatal("default planning marked explicit")
	}
	if len(selected) != 1 || selected[0].name != "c" || len(requested) != 1 || requested[0] != "c" {
		t.Fatalf("default gate with floors {c} planned selected=%v requested=%v, want only c", selected, requested)
	}
	skippedSet := map[string]bool{}
	for _, name := range skipped {
		skippedSet[name] = true
	}
	if skippedSet["c"] {
		t.Fatal("floored c reported as skipped in default planning")
	}
	// css has no floor: it must be skipped in a default run, never planned.
	if !skippedSet["css"] {
		t.Fatal("css without floor not reported skipped in default planning")
	}

	// Explicit selection keeps even an unfloored target (the gate then
	// fails on the missing floor instead of silently dropping it).
	selected, requested, explicit, skipped, err = planGrammargenCGOTargets(parseLangFilter("css"), floors, true, false)
	if err != nil || !explicit || len(selected) != 1 || selected[0].name != "css" || len(requested) != 1 || requested[0] != "css" || len(skipped) != 0 {
		t.Fatalf("explicit css planning: selected=%v requested=%v explicit=%v skipped=%v err=%v", selected, requested, explicit, skipped, err)
	}

	// Ratchet update without explicit langs must error before generation.
	if _, _, _, _, err := planGrammargenCGOTargets(nil, floors, true, true); err == nil {
		t.Fatal("ratchet update without explicit langs accepted, want error")
	} else if !strings.Contains(err.Error(), grammargenCGOLangsEnv) {
		t.Fatalf("ratchet-update error %q does not name %s", err, grammargenCGOLangsEnv)
	}
	// Ratchet update with explicit langs is planned.
	selected, _, explicit, _, err = planGrammargenCGOTargets(parseLangFilter("css"), floors, true, true)
	if err != nil || !explicit || len(selected) != 1 || selected[0].name != "css" {
		t.Fatalf("explicit ratchet planning: selected=%v explicit=%v err=%v", selected, explicit, err)
	}

	// A default run with a present but invalid floor entry must fail
	// naming the entry, not silently skip it (FU-041). css (no entry)
	// stays skipped, checked above.
	invalid := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": {Eligible: 0}}}
	if _, _, _, _, err := planGrammargenCGOTargets(nil, invalid, true, false); err == nil || !strings.Contains(err.Error(), `"c"`) {
		t.Fatalf("invalid-floor default planning err=%v, want error naming c", err)
	}
	invalidParity := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": {Eligible: 10, NoError: 5, TreeParity: 9}}}
	if _, _, _, _, err := planGrammargenCGOTargets(nil, invalidParity, true, false); err == nil || !strings.Contains(err.Error(), `"c"`) {
		t.Fatalf("tree_parity>no_error default planning err=%v, want error naming c", err)
	}
}

// TestGrammargenImportSourceFileDirect is the 2032-3 direct-file helper
// regression: a verified concrete path is read with no root check, while
// the at-root import keeps rejecting absolute paths outside its root.
func TestGrammargenImportSourceFileDirect(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	dirB := filepath.Join(rootB, "css", "src")
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	absPath := filepath.Join(dirB, "grammar.json")
	body := `{"name":"direct_css","rules":{"source_file":{"type":"BLANK"}}}` + "\n"
	if err := os.WriteFile(absPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(grammargenCGORootEnv, rootA)
	gram, err := importGrammargenSourceFile(absPath)
	if err != nil {
		t.Fatalf("importGrammargenSourceFile outside configured root: %v", err)
	}
	if gram.Name != "direct_css" {
		t.Fatalf("direct grammar name = %q, want direct_css", gram.Name)
	}
	// The at-root table import must still reject the same absolute path.
	if _, err := importGrammargenSourceAtRoot(grammargenCGOGrammar{name: "css", jsonPath: absPath}, rootA); err == nil {
		t.Fatal("importGrammargenSourceAtRoot accepted absolute path outside root, want error")
	}
}
