package main

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The nightly workflow saves a new harness image cache entry on every run,
// but ci.yml can only restore the newest entry for the current recipe
// digest. Older entries must be deleted after the save, or they fill the
// Actions cache and evict entries other jobs depend on.
func TestHarnessImageWorkflowDeletesStaleCachesAfterSave(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/harness-image.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	job, ok := wf.Jobs["image"]
	if !ok {
		t.Fatal("harness-image.yml has no image job")
	}
	saveIdx := -1
	for i, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/cache/save@") {
			saveIdx = i
			break
		}
	}
	if saveIdx < 0 {
		t.Fatal("harness-image.yml image job has no actions/cache/save step")
	}
	var cleanupRun string
	for _, step := range job.Steps[saveIdx+1:] {
		if strings.Contains(step.Run, "gh cache delete") {
			cleanupRun = step.Run
			break
		}
	}
	if cleanupRun == "" {
		t.Fatal("no step after actions/cache/save runs gh cache delete to remove stale harness image caches")
	}
	// 2050b-1: the cleanup must list only the run's own ref, otherwise a
	// workflow_dispatch run on a branch deletes main's harness image.
	foundRef := false
	for _, line := range strings.Split(cleanupRun, "\n") {
		if strings.Contains(line, "gh cache list") && strings.Contains(line, "--ref") && strings.Contains(line, "GITHUB_REF") {
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatal("cleanup step gh cache list call does not include --ref $GITHUB_REF (entries from other refs would be listed and deleted)")
	}
	// 2050b-2: if the save stored nothing (actions/cache/save only warns),
	// the cleanup must refuse to delete anything. A guard before the
	// delete loop must compare listed keys against saved_key, warn, and
	// exit 0 before any gh cache delete.
	const warning = "the new harness image cache entry was not found; stale entries were kept"
	deleteIdx := strings.Index(cleanupRun, "gh cache delete")
	lines := strings.Split(cleanupRun, "\n")
	loopLine := -1
	for i, line := range lines {
		if strings.Contains(line, "while read") {
			loopLine = i
			break
		}
	}
	if loopLine < 0 {
		t.Fatal("cleanup step has no delete loop (while read) after actions/cache/save")
	}
	preLoop := strings.Join(lines[:loopLine], "\n")
	if !strings.Contains(preLoop, "saved_key") {
		t.Fatal("cleanup step does not compare listed keys against saved_key before the delete loop")
	}
	if !strings.Contains(preLoop, warning) {
		t.Fatal("cleanup step does not warn that the new harness image cache entry was not found before the delete loop")
	}
	if !strings.Contains(preLoop, "exit 0") {
		t.Fatal("cleanup step does not exit before the delete loop when the saved key is missing")
	}
	warnIdx := strings.Index(cleanupRun, warning)
	if warnIdx > deleteIdx {
		t.Fatal("cleanup step guard (saved_key / not-found warning) must appear before any gh cache delete")
	}
}
