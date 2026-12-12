package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// If manifest publication fails after a language directory was published,
// the previously published generation (and its manifest) must be restored:
// backups are retained until finalizeCorpusManifest succeeds.
func TestManifestWriteFailureRollsBackPublishedGeneration(t *testing.T) {
	outDir := t.TempDir()
	oldContent := "old go content\n"
	mustWriteText(t, filepath.Join(outDir, "go", "old.go"), oldContent)
	sum := sha256.Sum256([]byte(oldContent))
	oldManifest := corpusManifest{
		Languages: []string{"go"},
		Entries: []corpusManifestEntry{{
			Language: "go", Bucket: "small", Bytes: int64(len(oldContent)),
			SHA256: hex.EncodeToString(sum[:]), SourcePath: "old.go",
			OutputPath: filepath.Join(outDir, "go", "old.go"),
		}},
	}
	manifestPath := filepath.Join(outDir, "manifest.json")
	if err := writeCorpusManifestAtomic(manifestPath, oldManifest); err != nil {
		t.Fatal(err)
	}
	manifestBytesBefore, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	srcRoot := t.TempDir()
	mustWriteSizedText(t, filepath.Join(srcRoot, "new.go"), 600)
	stageDir, err := createCorpusLanguageStage(outDir, "go")
	if err != nil {
		t.Fatal(err)
	}
	sel := selectedCorpusFile{corpusFile: corpusFile{AbsPath: filepath.Join(srcRoot, "new.go"), RelPath: "new.go", Size: 600, SourceRoot: srcRoot}, Bucket: "small"}
	entries, err := writeSelectedCorpusFilesToStage(stageDir, "go", []selectedCorpusFile{sel}, filepath.Join(t.TempDir(), "primary"), lockEntry{}, map[string]repoMetadata{}, defaultMaxBytes)
	if err != nil {
		t.Fatalf("write stage: %v", err)
	}
	published, err := publishCorpusLanguageOutputWithBackup(stageDir, outDir, "go")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if published.backupPath == "" {
		t.Fatal("expected a retained backup of the previous generation")
	}
	if _, err := os.Stat(published.backupPath); err != nil {
		t.Fatalf("retained backup missing before manifest publication: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(outDir, "go", "small__new.go")); err != nil || len(data) != 600 {
		t.Fatalf("new generation not published before manifest: %q %v", data, err)
	}

	origWriter := corpusManifestWriter
	t.Cleanup(func() { corpusManifestWriter = origWriter })
	corpusManifestWriter = func(string, corpusManifest) error {
		return errors.New("injected manifest write failure")
	}
	err = finalizeCorpusManifest(manifestPath, corpusManifest{Entries: entries}, []publishedCorpusLanguage{published})
	if err == nil || !strings.Contains(err.Error(), "injected manifest write failure") {
		t.Fatalf("finalize error = %v, want injected failure", err)
	}

	// The published generation must roll back to the old files whose
	// hashes the surviving manifest references.
	data, err := os.ReadFile(filepath.Join(outDir, "go", "old.go"))
	if err != nil || string(data) != oldContent {
		t.Fatalf("old generation not restored after manifest failure: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "go", "small__new.go")); !os.IsNotExist(err) {
		t.Fatalf("new generation still published after manifest failure: stat err=%v", err)
	}
	if _, err := os.Stat(published.backupPath); !os.IsNotExist(err) {
		t.Fatalf("backup left behind after rollback: stat err=%v", err)
	}
	manifestBytesAfter, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestBytesAfter) != string(manifestBytesBefore) {
		t.Fatalf("previous manifest changed after failed publication:\nbefore:\n%s\nafter:\n%s", manifestBytesBefore, manifestBytesAfter)
	}
}
