package realcorpus

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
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

func TestValidateExtractedWitnessesRejectsGitRebaseSourceOutsideT(t *testing.T) {
	source := "cat >todo <<-EOF &&\n\tpick $(git log -1 --format=%h J) # J\n\tfixup $(git log -1 --format=%h update-refs) # fixup! J # empty\n\tupdate-ref refs/heads/topic\n\tEOF\n"
	snips := FileSnippets("git_rebase", "t/t3404-rebase-interactive.sh", []byte(source))
	if len(snips) != 1 {
		t.Fatalf("expected 1 git_rebase snippet, got %d (%+v)", len(snips), snips)
	}
	content := string(NormalizeSnippetBytes(snips[0].Content))
	sum := sha256.Sum256([]byte(content))
	matches := func(rel string) bool { return true }

	setup := func(t *testing.T, sourcePath string) (string, string) {
		t.Helper()
		root, _, _ := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "t", "t3404-rebase-interactive.sh"), source)
		sourceWrite(t, filepath.Join(root, "scripts", "t9999-rebase-outside.sh"), source)
		commit := sourceCommitAll(t, root, "add rebase sources")
		dir := filepath.Join(root, ".gts-extracted", "git_rebase")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		outPath := ".gts-extracted/git_rebase/00001-abc.git-rebase-todo"
		sourceWrite(t, filepath.Join(root, filepath.FromSlash(outPath)), content)
		manifest := ExtractedManifest{
			Language: "git_rebase",
			Recipe:   "git_rebase",
			Commit:   commit,
			Snippets: []ExtractedSnippet{{
				SourcePath: sourcePath,
				OutputPath: outPath,
				SHA256:     hex.EncodeToString(sum[:]),
				Bytes:      len(content),
			}},
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "manifest.json"), string(data))
		return root, commit
	}

	t.Run("outside t rejected", func(t *testing.T) {
		root, commit := setup(t, "scripts/t9999-rebase-outside.sh")
		count, _, invalid := ValidateExtractedWitnesses(root, "git_rebase", commit, commit, matches)
		if count != 0 || !invalid {
			t.Fatalf("outside t witness count=%d invalid=%v, want 0/true", count, invalid)
		}
	})

	t.Run("inside t counts", func(t *testing.T) {
		root, commit := setup(t, "t/t3404-rebase-interactive.sh")
		count, _, invalid := ValidateExtractedWitnesses(root, "git_rebase", commit, commit, matches)
		if count != 1 || invalid {
			t.Fatalf("inside t witness count=%d invalid=%v, want 1/false", count, invalid)
		}
	})

	// When the commit has no t/ directory at all, the t/ restriction does
	// not apply: every committed source counts, including one outside t/.
	t.Run("outside t counts when commit has no t", func(t *testing.T) {
		root, _, _ := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "scripts", "t9999-rebase-outside.sh"), source)
		commit := sourceCommitAll(t, root, "add rebase source without t")
		dir := filepath.Join(root, ".gts-extracted", "git_rebase")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		outPath := ".gts-extracted/git_rebase/00001-abc.git-rebase-todo"
		sourceWrite(t, filepath.Join(root, filepath.FromSlash(outPath)), content)
		manifest := ExtractedManifest{
			Language: "git_rebase",
			Recipe:   "git_rebase",
			Commit:   commit,
			Snippets: []ExtractedSnippet{{
				SourcePath: "scripts/t9999-rebase-outside.sh",
				OutputPath: outPath,
				SHA256:     hex.EncodeToString(sum[:]),
				Bytes:      len(content),
			}},
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "manifest.json"), string(data))
		count, _, invalid := ValidateExtractedWitnesses(root, "git_rebase", commit, commit, matches)
		if count != 1 || invalid {
			t.Fatalf("no t fallback witness count=%d invalid=%v, want 1/false", count, invalid)
		}
	})
}

// batchRequestCountingWriteCloser counts the newline-terminated blob
// requests written to a batch's stdin, so a test can prove every read
// went through the batch process it started.
type batchRequestCountingWriteCloser struct {
	inner    io.WriteCloser
	requests *int
}

func (c *batchRequestCountingWriteCloser) Write(p []byte) (int, error) {
	*c.requests += bytes.Count(p, []byte("\n"))
	return c.inner.Write(p)
}

func (c *batchRequestCountingWriteCloser) Close() error { return c.inner.Close() }

func TestValidateExtractedWitnessesUsesOneCatFileBatch(t *testing.T) {
	root, _, _ := makeSourceRepo(t)
	sourceWrite(t, filepath.Join(root, "a.c"), "/* alpha comment */\n")
	sourceWrite(t, filepath.Join(root, "b.c"), "/* beta comment */\n")
	sourceWrite(t, filepath.Join(root, "c.c"), "/* gamma comment */\n")
	commit := sourceCommitAll(t, root, "add comment sources")
	writeWitnesses(t, root, "comment", commit, map[string]string{
		"a.c": "alpha comment\n",
		"b.c": "beta comment\n",
		"c.c": "gamma comment\n",
	}, 0)

	original := startCommittedBlobBatch
	defer func() { startCommittedBlobBatch = original }()
	starts := 0
	requests := 0
	startCommittedBlobBatch = func(root string) (*committedBlobBatch, error) {
		starts++
		batch, err := original(root)
		if err != nil {
			return nil, err
		}
		batch.stdin = &batchRequestCountingWriteCloser{inner: batch.stdin, requests: &requests}
		return batch, nil
	}

	count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, nil)
	if starts != 1 || requests != 3 || count != 3 || invalid {
		t.Fatalf("batch starts=%d requests=%d count=%d invalid=%v, want 1/3/3/false", starts, requests, count, invalid)
	}
}
