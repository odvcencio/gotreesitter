package realcorpus

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func conversionRepo(t *testing.T) (root, remote string) {
	t.Helper()
	isolateGitConfig(t)
	root = t.TempDir()
	remote = "https://example.invalid/conversion.git"
	sourceGit(t, root, "init")
	sourceGit(t, root, "remote", "add", "origin", remote)
	sourceGit(t, root, "config", "core.autocrlf", "false")
	sourceGit(t, root, "config", "core.safecrlf", "false")
	return root, remote
}

func recheckout(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
	sourceGit(t, root, "checkout", "--", rel)
}

func requireWorktreeBytes(t *testing.T, root, rel, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("setup: worktree %q = %q, want %q", rel, data, want)
	}
}

func requireBlobBytes(t *testing.T, root, commit, rel, want string) {
	t.Helper()
	data, err := ReadCommittedFile(root, commit, rel, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("setup: blob %q = %q, want %q", rel, data, want)
	}
}

func readGitIndex(t *testing.T, root string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// scratchTMPDIR points TMPDIR at a new empty directory. Call it after all
// setup, immediately before the call under test.
func scratchTMPDIR(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	return dir
}

func requireEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("TMPDIR not empty after call: %s", strings.Join(names, ", "))
	}
}

func TestVerifyWorktreeFileGitCheckoutConversion(t *testing.T) {
	const lf = "one\ntwo\n"
	const crlf = "one\r\ntwo\r\n"

	eolRepo := func(t *testing.T) (root, remote, commit string) {
		t.Helper()
		root, remote = conversionRepo(t)
		sourceWrite(t, filepath.Join(root, ".gitattributes"), "*.txt text eol=crlf\n")
		sourceWrite(t, filepath.Join(root, "a.txt"), lf)
		commit = sourceCommitAll(t, root, "seed")
		recheckout(t, root, "a.txt")
		requireBlobBytes(t, root, commit, "a.txt", lf)
		requireWorktreeBytes(t, root, "a.txt", crlf)
		return root, remote, commit
	}

	t.Run("LF blob under eol=crlf passes", func(t *testing.T) {
		root, remote, commit := eolRepo(t)
		id, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout: %v", err)
		}
		if !id.Verified {
			t.Fatalf("identity not verified: %+v", id)
		}
		before := readGitIndex(t, root)
		tmp := scratchTMPDIR(t)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "a.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted: %v", err)
		}
		cf, ok := id.LookupCommitted("a.txt")
		if !ok {
			t.Fatal("a.txt not found in committed files")
		}
		if err := id.VerifyWorktreeFile(cf); err != nil {
			t.Fatalf("VerifyWorktreeFile: %v", err)
		}
		if after := readGitIndex(t, root); !bytes.Equal(before, after) {
			t.Fatal(".git/index changed during verification")
		}
		requireEmptyDir(t, tmp)
		if out := sourceGit(t, root, "status", "--porcelain=v1"); strings.TrimSpace(out) != "" {
			t.Fatalf("git status after verification = %q, want clean", out)
		}
		requireWorktreeBytes(t, root, "a.txt", crlf)
	})

	t.Run("commit attributes apply when the worktree .gitattributes is missing", func(t *testing.T) {
		root, _, commit := eolRepo(t)
		if err := os.Remove(filepath.Join(root, ".gitattributes")); err != nil {
			t.Fatal(err)
		}
		if err := VerifyRegularFileMatchesCommitted(root, commit, "a.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted: %v", err)
		}
	})

	t.Run("raw blob bytes still pass under eol=crlf", func(t *testing.T) {
		root, _, commit := eolRepo(t)
		sourceWrite(t, filepath.Join(root, "a.txt"), lf)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "a.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted: %v", err)
		}
	})

	t.Run("CRLF blob under text=auto passes", func(t *testing.T) {
		root, remote := conversionRepo(t)
		sourceWrite(t, filepath.Join(root, "b.txt"), crlf)
		sourceCommitAll(t, root, "crlf blob")
		sourceWrite(t, filepath.Join(root, ".gitattributes"), "* text=auto\n")
		commit := sourceCommitAll(t, root, "attributes")
		requireBlobBytes(t, root, commit, "b.txt", crlf)
		recheckout(t, root, "b.txt")
		requireWorktreeBytes(t, root, "b.txt", crlf)
		id, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout: %v", err)
		}
		if !id.Verified {
			t.Fatalf("identity not verified: %+v", id)
		}
		if err := VerifyRegularFileMatchesCommitted(root, commit, "b.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted: %v", err)
		}
	})

	t.Run("bytes matching neither fail", func(t *testing.T) {
		for _, content := range []string{"one\r\nTWO\r\n", "one\r\ntwo\n", "one\r\ntwo\r\nthree\r\n"} {
			t.Run(fmt.Sprintf("content %q", content), func(t *testing.T) {
				root, _, commit := eolRepo(t)
				sourceWrite(t, filepath.Join(root, "a.txt"), content)
				before := readGitIndex(t, root)
				tmp := scratchTMPDIR(t)
				if err := VerifyRegularFileMatchesCommitted(root, commit, "a.txt"); err == nil {
					t.Fatalf("verification accepted %q matching neither blob nor checkout output", content)
				}
				if after := readGitIndex(t, root); !bytes.Equal(before, after) {
					t.Fatal(".git/index changed during verification")
				}
				requireEmptyDir(t, tmp)
			})
		}
	})

	t.Run("worktree attributes cannot widen the check", func(t *testing.T) {
		root, _ := conversionRepo(t)
		sourceWrite(t, filepath.Join(root, "sub", "d.txt"), lf)
		commit := sourceCommitAll(t, root, "seed")
		sourceWrite(t, filepath.Join(root, "sub", ".gitattributes"), "*.txt text eol=crlf\n")
		sourceWrite(t, filepath.Join(root, "sub", "d.txt"), crlf)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "sub/d.txt"); err == nil {
			t.Fatal("verification accepted CRLF widened by untracked worktree attributes")
		}
	})

	t.Run("modified skip-worktree file fails", func(t *testing.T) {
		root, _ := conversionRepo(t)
		sourceWrite(t, filepath.Join(root, "a.go"), "package a\n")
		commit := sourceCommitAll(t, root, "seed")
		sourceGit(t, root, "update-index", "--skip-worktree", "a.go")
		sourceWrite(t, filepath.Join(root, "a.go"), "package changed\n")
		if out := sourceGit(t, root, "status", "--porcelain=v1", "--untracked-files=no"); strings.TrimSpace(out) != "" {
			t.Fatalf("setup: git status = %q, want empty (git hides the change)", out)
		}
		before := readGitIndex(t, root)
		tmp := scratchTMPDIR(t)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "a.go"); err == nil {
			t.Fatal("verification accepted modified skip-worktree file")
		}
		if after := readGitIndex(t, root); !bytes.Equal(before, after) {
			t.Fatal(".git/index changed during verification")
		}
		requireEmptyDir(t, tmp)
		if out := sourceGit(t, root, "ls-files", "-v", "--", "a.go"); !strings.HasPrefix(out, "S ") {
			t.Fatalf("ls-files -v = %q, want S flag preserved", out)
		}
	})

	t.Run("entry without a commit fails closed", func(t *testing.T) {
		root, remote, commit := eolRepo(t)
		id, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout: %v", err)
		}
		cf, ok := id.LookupCommitted("a.txt")
		if !ok {
			t.Fatal("a.txt not found in committed files")
		}
		bare := CommittedFile{Path: cf.Path, Mode: cf.Mode, SHA: cf.SHA, Size: cf.Size}
		if err := (CheckoutIdentity{Root: root}).VerifyWorktreeFile(bare); err == nil {
			t.Fatal("verification accepted entry without a commit")
		}
	})

	t.Run("entry with another blob's id fails closed", func(t *testing.T) {
		root, remote, commit := eolRepo(t)
		id, err := VerifyCheckout(root, remote, commit)
		if err != nil {
			t.Fatalf("VerifyCheckout: %v", err)
		}
		cf, ok := id.LookupCommitted("a.txt")
		if !ok {
			t.Fatal("a.txt not found in committed files")
		}
		other, ok := id.LookupCommitted(".gitattributes")
		if !ok {
			t.Fatal(".gitattributes not found in committed files")
		}
		bad := cf
		bad.SHA = other.SHA
		if err := id.VerifyWorktreeFile(bad); err == nil {
			t.Fatal("verification accepted entry carrying another blob's id")
		}
	})

	t.Run("nested attributes from the commit decide", func(t *testing.T) {
		root, _ := conversionRepo(t)
		sourceWrite(t, filepath.Join(root, ".gitattributes"), "*.txt text eol=crlf\n")
		sourceWrite(t, filepath.Join(root, "sub", ".gitattributes"), "*.txt -text\n")
		sourceWrite(t, filepath.Join(root, "sub", "b.txt"), lf)
		sourceWrite(t, filepath.Join(root, "sub", "deep", ".gitattributes"), "*.txt text eol=crlf\n")
		sourceWrite(t, filepath.Join(root, "sub", "deep", "c.txt"), lf)
		commit := sourceCommitAll(t, root, "seed")
		recheckout(t, root, "sub/b.txt")
		recheckout(t, root, "sub/deep/c.txt")
		requireWorktreeBytes(t, root, "sub/b.txt", lf)
		requireWorktreeBytes(t, root, "sub/deep/c.txt", crlf)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "sub/deep/c.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted sub/deep/c.txt: %v", err)
		}
		if err := VerifyRegularFileMatchesCommitted(root, commit, "sub/b.txt"); err != nil {
			t.Fatalf("VerifyRegularFileMatchesCommitted sub/b.txt: %v", err)
		}
		sourceWrite(t, filepath.Join(root, "sub", "b.txt"), crlf)
		if err := VerifyRegularFileMatchesCommitted(root, commit, "sub/b.txt"); err == nil {
			t.Fatal("verification accepted CRLF for sub/b.txt despite -text")
		}
	})
}

func writeConversionManifest(t *testing.T, root, commit, sourcePath string, snippets int) {
	t.Helper()
	content := "hello extracted comment\n"
	sum := sha256.Sum256([]byte(content))
	dir := filepath.Join(root, ".gts-extracted", "comment")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := ExtractedManifest{
		Language:       "comment",
		Recipe:         "comment",
		Commit:         commit,
		ExtractedFiles: snippets,
	}
	for i := 0; i < snippets; i++ {
		name := fmt.Sprintf("%05d-abc.comment", i+1)
		sourceWrite(t, filepath.Join(dir, name), content)
		manifest.Snippets = append(manifest.Snippets, ExtractedSnippet{
			SourcePath: sourcePath,
			OutputPath: ".gts-extracted/comment/" + name,
			SHA256:     hex.EncodeToString(sum[:]),
			Bytes:      len(content),
		})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ExtractedBytes = int64(snippets * len(content))
	data, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sourceWrite(t, filepath.Join(dir, "manifest.json"), string(data))
}

func TestValidateExtractedWitnessesAcceptsConvertedSource(t *testing.T) {
	root, _ := conversionRepo(t)
	sourceWrite(t, filepath.Join(root, ".gitattributes"), "*.c text eol=crlf\n")
	sourceWrite(t, filepath.Join(root, "src.c"), "/* hello extracted comment */\nint x;\n")
	commit := sourceCommitAll(t, root, "seed")
	recheckout(t, root, "src.c")
	requireWorktreeBytes(t, root, "src.c", "/* hello extracted comment */\r\nint x;\r\n")
	writeConversionManifest(t, root, commit, "src.c", 1)
	matches := func(string) bool { return true }
	count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
	if count != 1 || invalid {
		t.Fatalf("converted source witness count=%d invalid=%v, want 1/false", count, invalid)
	}
	sourceWrite(t, filepath.Join(root, "src.c"), "/* hello extracted comment */\r\nint y;\r\n")
	count, _, invalid = ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
	if count != 0 || !invalid {
		t.Fatalf("tampered converted source witness count=%d invalid=%v, want 0/true", count, invalid)
	}
}

func TestValidateExtractedWitnessesVerifiesEachSourceOnce(t *testing.T) {
	root, _ := conversionRepo(t)
	sourceWrite(t, filepath.Join(root, ".gitattributes"), "*.c filter=count\n")
	blob := "/* hello extracted comment */\nint x;\n"
	sourceWrite(t, filepath.Join(root, "src.c"), blob)
	commit := sourceCommitAll(t, root, "seed")
	counter := filepath.Join(t.TempDir(), "smudge-runs")
	sourceGit(t, root, "config", "filter.count.smudge", "echo run >>'"+counter+"'; cat; echo '/* smudged */'")
	sourceWrite(t, filepath.Join(root, "src.c"), blob+"/* smudged */\n")
	writeConversionManifest(t, root, commit, "src.c", 3)
	matches := func(string) bool { return true }
	count, _, invalid := ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
	if count != 3 || invalid {
		t.Fatalf("smudged source witness count=%d invalid=%v, want 3/false", count, invalid)
	}
	runs, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if string(runs) != "run\n" {
		t.Fatalf("smudge filter runs = %q, want exactly one run", runs)
	}
	sourceWrite(t, filepath.Join(root, "src.c"), blob+"/* SMUDGED */\n")
	count, _, invalid = ValidateExtractedWitnesses(root, "comment", commit, commit, matches)
	if count != 0 || !invalid {
		t.Fatalf("tampered smudged source witness count=%d invalid=%v, want 0/true", count, invalid)
	}
}
