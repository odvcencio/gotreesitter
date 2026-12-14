package realcorpus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sourceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func sourceWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sourceCommitAll(t *testing.T, dir, msg string) string {
	t.Helper()
	sourceGit(t, dir, "-c", "user.name=gotreesitter-test", "-c", "user.email=test@example.invalid", "add", "-A")
	sourceGit(t, dir, "-c", "user.name=gotreesitter-test", "-c", "user.email=test@example.invalid", "commit", "-m", msg)
	return strings.TrimSpace(sourceGit(t, dir, "rev-parse", "HEAD"))
}

func makeSourceRepo(t *testing.T) (root, remote, commit string) {
	t.Helper()
	root = t.TempDir()
	remote = "https://example.invalid/repo.git"
	sourceGit(t, root, "init")
	sourceGit(t, root, "remote", "add", "origin", remote)
	sourceWrite(t, filepath.Join(root, "a.go"), "package a\n")
	sourceWrite(t, filepath.Join(root, "sub", "b.go"), "package b\n")
	if err := os.Symlink("a.go", filepath.Join(root, "link.go")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	commit = sourceCommitAll(t, root, "seed")
	return root, remote, commit
}

func TestVerifiedSourceIdentity(t *testing.T) {
	t.Run("clean pinned checkout", func(t *testing.T) {
		root, remote, commit := makeSourceRepo(t)
		id, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout: %v", err)
		}
		if !id.Verified || !id.Pinned || id.ActualCommit != commit {
			t.Fatalf("identity = %+v", id)
		}
		found := map[string]CommittedFile{}
		for _, cf := range id.CommittedFiles {
			found[cf.Path] = cf
		}
		if _, ok := found["a.go"]; !ok {
			t.Fatalf("committed a.go missing: %#v", found)
		}
		if _, ok := found["link.go"]; ok {
			t.Fatalf("committed symlink must be excluded: %#v", found)
		}
		// Untracked files are not committed evidence.
		sourceWrite(t, filepath.Join(root, "untracked.go"), "package u\n")
		id2, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout with untracked file: %v", err)
		}
		for _, cf := range id2.CommittedFiles {
			if cf.Path == "untracked.go" {
				t.Fatalf("untracked file enumerated as committed: %#v", cf)
			}
		}
	})

	t.Run("wrong HEAD", func(t *testing.T) {
		root, remote, _ := makeSourceRepo(t)
		id, err := VerifyCheckout(root, remote, strings.Repeat("0", 40))
		if err == nil {
			t.Fatal("expected wrong-HEAD error")
		}
		if id.Pinned {
			t.Fatalf("wrong HEAD must not be pinned: %+v", id)
		}
	})

	t.Run("wrong origin", func(t *testing.T) {
		root, _, commit := makeSourceRepo(t)
		id, err := VerifyCheckout(root, "https://example.invalid/other.git", commit)
		if err == nil {
			t.Fatal("expected wrong-origin error")
		}
		if id.RemoteMatches || id.Pinned {
			t.Fatalf("wrong origin identity = %+v", id)
		}
	})

	t.Run("modified tracked bytes", func(t *testing.T) {
		root, remote, commit := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "a.go"), "package changed\n")
		id, err := VerifyCheckout(root, remote, commit)
		if err == nil {
			t.Fatal("expected tracked-modification error")
		}
		if id.Verified {
			t.Fatalf("modified checkout must not verify: %+v", id)
		}
		if err := VerifyRegularFileMatchesCommitted(root, commit, "a.go"); err == nil {
			t.Fatal("modified file must not match committed blob")
		}
	})

	t.Run("subdir is not top level", func(t *testing.T) {
		root, remote, commit := makeSourceRepo(t)
		if _, err := VerifyCheckout(filepath.Join(root, "sub"), remote, commit); err == nil {
			t.Fatal("expected top-level error for subdirectory")
		}
	})

	t.Run("plain directory rejected", func(t *testing.T) {
		dir := t.TempDir()
		sourceWrite(t, filepath.Join(dir, "a.go"), "package a\n")
		if _, err := VerifyCheckout(dir, "https://example.invalid/repo.git", strings.Repeat("1", 40)); err == nil {
			t.Fatal("expected error for non-git directory")
		}
	})

	t.Run("committed content readable from pin", func(t *testing.T) {
		root, _, commit := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "a.go"), "package changed longer\n")
		data, err := ReadCommittedFile(root, commit, "a.go", 1024)
		if err != nil {
			t.Fatalf("ReadCommittedFile: %v", err)
		}
		if string(data) != "package a\n" {
			t.Fatalf("committed bytes = %q, want pinned content", data)
		}
		if _, err := ReadCommittedFile(root, commit, "link.go", 1024); err == nil {
			t.Fatal("committed symlink must not be readable as a regular blob")
		}
		if _, err := ReadCommittedFile(root, commit, "../escape.go", 1024); err == nil {
			t.Fatal("escaping path must be rejected")
		}
	})
}

func TestExtractedSourceIdentity(t *testing.T) {
	content := "hello extracted comment\n"
	sum := sha256.Sum256([]byte(content))

	setup := func(t *testing.T, manifestCommit string, fileContent string) (string, string) {
		t.Helper()
		root, _, _ := makeSourceRepo(t)
		sourceWrite(t, filepath.Join(root, "src.c"), "/* hello extracted comment */\n")
		commit := sourceCommitAll(t, root, "add src")
		if manifestCommit == "" {
			manifestCommit = commit
		}
		dir := filepath.Join(root, ".gts-extracted", "comment")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "00001-abc.comment"), fileContent)
		manifest := ExtractedManifest{
			Language: "comment",
			Recipe:   "comment",
			Commit:   manifestCommit,
			Snippets: []ExtractedSnippet{{
				SourcePath: "src.c",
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
		return root, commit
	}
	matches := func(rel string) bool { return strings.HasSuffix(rel, ".comment") }

	t.Run("valid witness", func(t *testing.T) {
		root, commit := setup(t, "", content)
		count, bytes, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 1 || bytes != int64(len(content)) || invalid {
			t.Fatalf("count=%d bytes=%d invalid=%v", count, bytes, invalid)
		}
	})

	t.Run("arbitrary file without manifest is not a witness", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, ".gts-extracted", "comment")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sourceWrite(t, filepath.Join(dir, "arbitrary.comment"), content)
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", strings.Repeat("a", 40), strings.Repeat("a", 40), matches)
		if count != 0 || invalid {
			t.Fatalf("count=%d invalid=%v, want 0/false", count, invalid)
		}
	})

	t.Run("tampered witness bytes rejected", func(t *testing.T) {
		root, commit := setup(t, "", "tampered content here\n")
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 0 || !invalid {
			t.Fatalf("count=%d invalid=%v, want 0/true", count, invalid)
		}
	})

	t.Run("wrong source commit rejected", func(t *testing.T) {
		root, commit := setup(t, strings.Repeat("b", 40), content)
		count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
		if count != 0 || !invalid {
			t.Fatalf("count=%d invalid=%v, want 0/true", count, invalid)
		}
	})
}

func TestCommittedBlobBatchResyncsAfterOversized(t *testing.T) {
	root, _, commit := makeSourceRepo(t)
	files, err := CommittedRegularFiles(root, commit)
	if err != nil {
		t.Fatal(err)
	}
	var first, second CommittedFile
	for _, cf := range files {
		switch cf.Path {
		case "a.go":
			first = cf
		case "sub/b.go":
			second = cf
		}
	}
	if first.SHA == "" || second.SHA == "" {
		t.Fatalf("missing committed files: %+v", files)
	}
	batch, err := startCommittedBlobBatch(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = batch.Close() }()

	// Force the discard path: unknown size, so the batch writes the
	// request and must skip the whole payload before the next read.
	oversized := first
	oversized.Size = -1
	if _, err := batch.readBlob(oversized, 1); err == nil {
		t.Fatal("readBlob with 1-byte limit accepted oversized blob")
	}
	// A known-size oversized request is refused before writing.
	if _, err := batch.readBlob(second, 1); err == nil {
		t.Fatal("readBlob with 1-byte limit accepted oversized second blob")
	}
	data, err := batch.readBlob(second, second.Size)
	if err != nil {
		t.Fatalf("readBlob after oversized: %v", err)
	}
	if string(data) != "package b\n" {
		t.Fatalf("second blob = %q, want committed bytes", data)
	}
	data, err = batch.readBlob(first, first.Size)
	if err != nil {
		t.Fatalf("readBlob first after resync: %v", err)
	}
	if string(data) != "package a\n" {
		t.Fatalf("first blob = %q, want committed bytes", data)
	}
}

func TestStartCommittedBlobBatchReadsCommittedFile(t *testing.T) {
	root, _, commit := makeSourceRepo(t)
	files, err := CommittedRegularFiles(root, commit)
	if err != nil {
		t.Fatal(err)
	}
	var aFile, bFile CommittedFile
	for _, cf := range files {
		switch cf.Path {
		case "a.go":
			aFile = cf
		case "sub/b.go":
			bFile = cf
		}
	}
	if aFile.SHA == "" || bFile.SHA == "" {
		t.Fatalf("missing committed files: %+v", files)
	}
	batch, err := StartCommittedBlobBatch(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = batch.Close() }()

	data, err := batch.ReadBlob(aFile, aFile.Size)
	if err != nil {
		t.Fatalf("ReadBlob a.go: %v", err)
	}
	if string(data) != "package a\n" {
		t.Fatalf("a.go blob = %q, want committed bytes", data)
	}
	if _, err := batch.ReadBlob(bFile, 1); err == nil {
		t.Fatal("ReadBlob with 1-byte limit accepted oversized blob")
	}
	wrong := bFile
	wrong.SHA = strings.Repeat("0", 40)
	if _, err := batch.ReadBlob(wrong, wrong.Size); err == nil {
		t.Fatal("ReadBlob accepted a blob ID that is not in the commit")
	}
	data, err = batch.ReadBlob(bFile, bFile.Size)
	if err != nil {
		t.Fatalf("ReadBlob after refused reads: %v", err)
	}
	if string(data) != "package b\n" {
		t.Fatalf("b.go blob = %q, want committed bytes", data)
	}
}
