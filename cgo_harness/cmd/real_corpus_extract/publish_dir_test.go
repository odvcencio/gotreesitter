package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishDir_BackupRemovalFailureWarns(t *testing.T) {
	parent := t.TempDir()
	outDir := filepath.Join(parent, "comment")
	staged := filepath.Join(parent, ".extract-staged")
	for _, dir := range []string{outDir, staged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staged, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	injected := errors.New("injected backup removal failure")
	origRemoveAll := publishRemoveAll
	t.Cleanup(func() { publishRemoveAll = origRemoveAll })
	publishRemoveAll = func(string) error { return injected }

	var warnings bytes.Buffer
	orig := publishWarn
	publishWarn = &warnings
	t.Cleanup(func() { publishWarn = orig })

	if err := publishDir(staged, outDir); err != nil {
		t.Fatalf("publishDir error = %v, want nil (new output is published even when the backup cannot be removed)", err)
	}
	data, err := os.ReadFile(filepath.Join(outDir, "new.txt"))
	if err != nil {
		t.Fatalf("new output not in place after publish: %v", err)
	}
	if string(data) != "new\n" {
		t.Fatalf("new output = %q, want %q", data, "new\n")
	}
	backups, err := filepath.Glob(outDir + ".prev-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("backups left behind = %v, want the one backup that could not be removed", backups)
	}
	if !strings.Contains(warnings.String(), backups[0]) {
		t.Fatalf("warning %q does not name the backup folder %q", warnings.String(), backups[0])
	}
	if !strings.Contains(warnings.String(), injected.Error()) {
		t.Fatalf("warning %q does not name the removal error %q", warnings.String(), injected.Error())
	}
	if !strings.Contains(warnings.String(), "warning") {
		t.Fatalf("warning %q does not say it is a warning", warnings.String())
	}
}
