package realcorpus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Extracted witnesses must be backed by a source file that is a committed
// regular file at the manifest commit, with matching worktree bytes. An
// untracked source must not satisfy admission.
func TestValidateExtractedWitnessesRequiresCommittedSource(t *testing.T) {
	content := "hello extracted comment\n"
	sum := sha256.Sum256([]byte(content))
	matches := func(rel string) bool { return true }

	writeManifest := func(t *testing.T, root, commit, sourcePath string) {
		t.Helper()
		dir := filepath.Join(root, ".gts-extracted", "comment")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "00001-abc.comment"), content)
		manifest := ExtractedManifest{
			Language: "comment",
			Recipe:   "comment",
			Commit:   commit,
			Snippets: []ExtractedSnippet{{
				SourcePath: sourcePath,
				OutputPath: ".gts-extracted/comment/00001-abc.comment",
				SHA256:     hex.EncodeToString(sum[:]),
				Bytes:      len(content),
			}},
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "manifest.json"), string(data))
	}

	t.Run("committed source counts", func(t *testing.T) {
		root, _, _ := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "src.c"), "/* hello extracted comment */\n")
		commit := sourceCommitAll(t, root, "add src")
		writeManifest(t, root, commit, "src.c")
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 1 || invalid {
			t.Fatalf("committed source witness count=%d invalid=%v, want 1/false", count, invalid)
		}
	})

	t.Run("untracked source rejected", func(t *testing.T) {
		root, _, commit := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "untracked.c"), "/* hello extracted comment */\n")
		writeManifest(t, root, commit, "untracked.c")
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 0 || !invalid {
			t.Fatalf("untracked source witness count=%d invalid=%v, want 0/true", count, invalid)
		}
	})

	t.Run("missing source rejected", func(t *testing.T) {
		root, _, commit := makeSourceRepo(t)
		writeManifest(t, root, commit, "a.c")
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 0 || !invalid {
			t.Fatalf("missing source witness count=%d invalid=%v, want 0/true", count, invalid)
		}
	})
}
