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
	for _, step := range job.Steps[saveIdx+1:] {
		if strings.Contains(step.Run, "gh cache delete") {
			return
		}
	}
	t.Fatal("no step after actions/cache/save runs gh cache delete to remove stale harness image caches")
}
