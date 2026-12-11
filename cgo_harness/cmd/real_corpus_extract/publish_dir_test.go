package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishDir_BackupRemovalFailureWarns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: root ignores directory permissions, so the backup removal would not fail")
	}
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
	locked := filepath.Join(outDir, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "old.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Removing old.txt needs write permission on locked; without it
	// os.RemoveAll(backup) fails.
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.Walk(parent, func(path string, info os.FileInfo, err error) error {
			if err == nil && info.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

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
	if !strings.Contains(warnings.String(), "warning") {
		t.Fatalf("warning %q does not say it is a warning", warnings.String())
	}
}
