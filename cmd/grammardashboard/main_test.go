package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

func TestBuildCurrentRepo(t *testing.T) {
	root := repoRoot(t)
	dash, err := Build(root)
	if err != nil {
		t.Fatalf("Build(%s): %v", root, err)
	}
	s := dash.Summary
	if s.TotalGrammars != 206 {
		t.Fatalf("TotalGrammars=%d, want 206", s.TotalGrammars)
	}
	if s.Top50Total != 50 {
		t.Fatalf("Top50Total=%d, want 50", s.Top50Total)
	}
	if s.Top100Total != 100 {
		t.Fatalf("Top100Total=%d, want 100", s.Top100Total)
	}
	if s.TailTotal != s.TotalGrammars-s.Top100Total {
		t.Fatalf("TailTotal=%d, want %d", s.TailTotal, s.TotalGrammars-s.Top100Total)
	}
	if s.CertifiedGrammars+s.LegacyOnlyGrammars != s.TotalGrammars {
		t.Fatalf("certified (%d) + legacy (%d) != total (%d)", s.CertifiedGrammars, s.LegacyOnlyGrammars, s.TotalGrammars)
	}
	if s.FreshTS2GoBlobs+s.OwnedGrammargenBlobs+s.StaleBlobs != s.TotalGrammars {
		t.Fatalf("fresh (%d) + own (%d) + stale (%d) != total (%d)", s.FreshTS2GoBlobs, s.OwnedGrammargenBlobs, s.StaleBlobs, s.TotalGrammars)
	}
	if s.OwnershipOwn+s.OwnershipLead+s.OwnershipMirror != s.TotalGrammars {
		t.Fatalf("ownership counts (%d+%d+%d) != total (%d)", s.OwnershipOwn, s.OwnershipLead, s.OwnershipMirror, s.TotalGrammars)
	}
	if s.CertifiedGrammars == 0 || s.RouteEntryPoints == 0 {
		t.Fatalf("unexpected zero certified (%d) or route entry points (%d)", s.CertifiedGrammars, s.RouteEntryPoints)
	}

	byName := make(map[string]GrammarStatus, len(dash.Grammars))
	for _, g := range dash.Grammars {
		if len(g.BlobSHA256) != 64 {
			t.Errorf("%s: blob sha256 length=%d, want 64", g.Name, len(g.BlobSHA256))
		}
		byName[g.Name] = g
	}

	// Verify the six v1 top-50 replacements from docs/v1-design.md.
	for _, name := range []string{"dockerfile", "proto", "groovy", "vue", "solidity", "matlab"} {
		g, ok := byName[name]
		if !ok {
			t.Fatalf("missing v1 top-50 replacement grammar %q", name)
		}
		if g.Cohort != "top50" || g.CohortRank < 1 || g.CohortRank > 50 {
			t.Errorf("%s: cohort=%q rank=%d, want top50 (1..50)", name, g.Cohort, g.CohortRank)
		}
	}
	for i, name := range []string{"json5", "gomod", "ini", "d", "awk", "elm"} {
		g, ok := byName[name]
		if !ok {
			t.Fatalf("missing displaced top-100 grammar %q", name)
		}
		wantRank := 51 + i
		if g.Cohort != "top100" || g.CohortRank != wantRank {
			t.Errorf("%s: cohort=%q rank=%d, want top100 #%d", name, g.Cohort, g.CohortRank, wantRank)
		}
	}

	// Verify owned grammars and key certified capability flags.
	for _, name := range []string{"go", "regex", "swift", "yaml"} {
		g := byName[name]
		if g.MaintenanceClass != "own" || g.Freshness != "own" {
			t.Errorf("%s: maintenance=%q freshness=%q, want own/own", name, g.MaintenanceClass, g.Freshness)
		}
	}
	for _, name := range []string{"c", "cpp", "java"} {
		g := byName[name]
		if !g.Certified || !containsString(g.Providers, "table-v1") {
			t.Errorf("%s: certified=%v providers=%v, want table-v1", name, g.Certified, g.Providers)
		}
	}
	if !containsString(byName["json"].Modes, "Ranges") {
		t.Errorf("json modes=%v, want Ranges", byName["json"].Modes)
	}
	if !containsString(byName["javascript"].Modes, "Forest") {
		t.Errorf("javascript modes=%v, want Forest", byName["javascript"].Modes)
	}
	if !containsString(byName["powershell"].Modes, "ErrReuse") {
		t.Errorf("powershell modes=%v, want ErrReuse", byName["powershell"].Modes)
	}
	if byName["scss"].Shortcut != "token-stable" {
		t.Errorf("scss shortcut=%q, want token-stable", byName["scss"].Shortcut)
	}

	// Markdown must be deterministic and well under the 200,000-byte docs guard.
	md1 := RenderMarkdown(dash)
	md2 := RenderMarkdown(dash)
	if md1 != md2 {
		t.Fatal("RenderMarkdown is not deterministic")
	}
	if len(md1) >= 200000 {
		t.Fatalf("rendered markdown is %d bytes, exceeds 200,000-byte docs limit", len(md1))
	}
}

func TestCheckPassesOnFreshAndFailsOnStale(t *testing.T) {
	root := repoRoot(t)

	// Checked-in docs/grammar-dashboard.md must be up to date.
	var checkedInOut bytes.Buffer
	if err := run(config{repoRoot: root, check: true, checkMD: defaultDashboardRelPath}, &checkedInOut); err != nil {
		t.Fatalf("checked-in %s failed -check: %v", defaultDashboardRelPath, err)
	}
	if !strings.Contains(checkedInOut.String(), "ok - ") {
		t.Fatalf("unexpected -check output: %q", checkedInOut.String())
	}

	// Write a fresh copy to a temp path, verify -check passes, then mutate it
	// and verify -check fails.
	tmpDir := t.TempDir()
	mdPath := filepath.Join(tmpDir, "grammar-dashboard.md")
	var out bytes.Buffer
	if err := run(config{repoRoot: root, writeMD: mdPath}, &out); err != nil {
		t.Fatalf("-write-md failed: %v", err)
	}

	out.Reset()
	if err := run(config{repoRoot: root, check: true, checkMD: mdPath}, &out); err != nil {
		t.Fatalf("-check failed on freshly written file: %v", err)
	}

	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	stale := strings.Replace(string(raw), "| Certified grammars (`internal/ccore`) |", "| Certified grammars (STALE) |", 1)
	if stale == string(raw) {
		t.Fatal("failed to mutate dashboard content for stale test")
	}
	if err := os.WriteFile(mdPath, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	err = run(config{repoRoot: root, check: true, checkMD: mdPath}, &out)
	if err == nil {
		t.Fatal("expected -check to fail on stale markdown content, got nil")
	}
	if !strings.Contains(err.Error(), "out of date") || !strings.Contains(err.Error(), "first diff at line") {
		t.Fatalf("unexpected stale -check error: %v", err)
	}

	// Missing target file must fail -check.
	missingPath := filepath.Join(tmpDir, "does-not-exist.md")
	if err := run(config{repoRoot: root, check: true, checkMD: missingPath}, &out); err == nil {
		t.Fatal("expected -check to fail on missing file, got nil")
	}
}

func TestWriteJSONAndFlagValidation(t *testing.T) {
	root := repoRoot(t)
	tmpDir := t.TempDir()
	jsonPath := filepath.Join(tmpDir, "dashboard.json")

	var out bytes.Buffer
	if err := run(config{repoRoot: root, writeJSON: jsonPath}, &out); err != nil {
		t.Fatalf("-write-json failed: %v", err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Dashboard
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal generated JSON: %v", err)
	}
	if decoded.SchemaVersion != schemaVersion {
		t.Errorf("schema_version=%d, want %d", decoded.SchemaVersion, schemaVersion)
	}
	if len(decoded.Grammars) != 206 || decoded.Summary.TotalGrammars != 206 {
		t.Errorf("got %d grammars (summary=%d), want 206", len(decoded.Grammars), decoded.Summary.TotalGrammars)
	}

	if err := run(config{repoRoot: root, check: true, writeMD: filepath.Join(tmpDir, "x.md")}, &out); err == nil {
		t.Fatal("expected error combining -check and -write-md")
	}
	if err := run(config{repoRoot: root, check: true, writeJSON: jsonPath}, &out); err == nil {
		t.Fatal("expected error combining -check and -write-json")
	}
}

func TestParsersRejectMalformedInputs(t *testing.T) {
	dir := t.TempDir()

	badDesign := filepath.Join(dir, "v1-design.md")
	if err := os.WriteFile(badDesign, []byte("# Design\nno top-50 section\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseTop50Replacements(badDesign); err == nil {
		t.Fatal("expected parseTop50Replacements error on missing section")
	}

	badRoadmap := filepath.Join(dir, "roadmap.md")
	if err := os.WriteFile(badRoadmap, []byte("### The top 100 for the next minor release\nno code fence\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseRoadmapTop100Tail(badRoadmap); err == nil {
		t.Fatal("expected parseRoadmapTop100Tail error on missing code block")
	}

	badRoute := filepath.Join(dir, "route.golden")
	if err := os.WriteFile(badRoute, []byte("go\tparser_parse\tbogus:fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadRouteReachability(badRoute); err == nil {
		t.Fatal("expected loadRouteReachability error on unknown engine")
	}

	badOwn := filepath.Join(dir, "ownership.go")
	if err := os.WriteFile(badOwn, []byte("package grammars\nvar other = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOwnership(badOwn); err == nil {
		t.Fatal("expected loadOwnership error on missing grammarOwnershipManifest")
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
