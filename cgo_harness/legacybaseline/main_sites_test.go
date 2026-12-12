package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReadTimeSitesRejectsDuplicateAndFreshLabels: duplicate site labels
// made validateTimeOrder accept an order naming the label once while
// measureTimeOrder silently kept only the last site with that label, and
// the reserved label "fresh" collided with the fresh-parse workload.
func TestReadTimeSitesRejectsDuplicateAndFreshLabels(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	dup := write("dup.json", `{"sites":[{"label":"edit","text":"eA==","edit":{}},{"label":"edit","text":"eQ==","edit":{}}]}`)
	if _, err := readTimeSites(dup); err == nil {
		t.Fatal("two sites labelled \"edit\" accepted, want rejection")
	}
	fresh := write("fresh.json", `{"sites":[{"label":"fresh","text":"eA==","edit":{}}]}`)
	if _, err := readTimeSites(fresh); err == nil {
		t.Fatal("a site labelled \"fresh\" accepted, want rejection")
	}
	good := write("good.json", `{"sites":[{"label":"edit","text":"eA==","edit":{}},{"label":"typed","text":"eQ==","edit":{}}]}`)
	if sites, err := readTimeSites(good); err != nil || len(sites) != 2 {
		t.Fatalf("distinct labels rejected: sites=%v err=%v", sites, err)
	}
}
