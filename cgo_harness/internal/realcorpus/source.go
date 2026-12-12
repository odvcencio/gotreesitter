package realcorpus

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// CommittedFile is one regular blob in a pinned commit's tree.
type CommittedFile struct {
	Path string
	Mode string
	SHA  string
	Size int64
}

// CheckoutIdentity is the observed identity of a corpus source checkout.
type CheckoutIdentity struct {
	Root                 string
	ExpectedRemote       string
	ActualRemote         string
	RemoteMatches        bool
	ExpectedCommit       string
	ActualCommit         string
	Pinned               bool
	Verified             bool
	CommittedFiles       []CommittedFile
	TrackedModifications []string
}

// CanonicalRemote normalizes a remote URL or local path for identity
// comparison: scheme/userinfo and a trailing ".git" are dropped, and scp-style
// "git@host:path" remotes become "host/path".
func CanonicalRemote(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 {
			if slash := strings.Index(rest, "/"); slash < 0 || at < slash {
				rest = rest[at+1:]
			}
		}
		s = rest
	} else if strings.HasPrefix(s, "git@") {
		rest := strings.TrimPrefix(s, "git@")
		if colon := strings.Index(rest, ":"); colon >= 0 {
			s = rest[:colon] + "/" + rest[colon+1:]
		}
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	if len(s) >= 4 && strings.EqualFold(s[len(s)-4:], ".git") {
		s = s[:len(s)-4]
	}
	s = strings.TrimSuffix(s, "/")
	if s != "" && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, ".") {
		if slash := strings.Index(s, "/"); slash > 0 {
			s = strings.ToLower(s[:slash]) + s[slash:]
		} else {
			s = strings.ToLower(s)
		}
	}
	return s
}

func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			msg := strings.TrimSpace(string(exitErr.Stderr))
			if msg != "" {
				return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
			}
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

func samePath(a, b string) bool {
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return p
	}
	return clean(a) == clean(b)
}

func isHexCommit(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// CommittedRegularFiles enumerates regular blobs (modes 100644/100755) in the
// tree of commit using NUL-delimited ls-tree output. Symlink (120000) and
// gitlink (160000) entries are excluded.
func CommittedRegularFiles(root, commit string) ([]CommittedFile, error) {
	commit = strings.TrimSpace(commit)
	if commit == "" || strings.HasPrefix(commit, "-") {
		return nil, fmt.Errorf("invalid commit %q", commit)
	}
	out, err := gitOutput(root, "ls-tree", "-r", "-l", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	var files []CommittedFile
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		meta, path, found := strings.Cut(entry, "\t")
		if !found {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 4 {
			continue
		}
		mode, typ, sha, sizeText := fields[0], fields[1], fields[2], fields[3]
		if typ != "blob" || (mode != "100644" && mode != "100755") {
			continue
		}
		size := int64(-1)
		if sizeText != "-" {
			if parsed, err := strconv.ParseInt(sizeText, 10, 64); err == nil {
				size = parsed
			}
		}
		files = append(files, CommittedFile{Path: filepath.ToSlash(path), Mode: mode, SHA: sha, Size: size})
	}
	return files, nil
}

// LookupCommitted returns the committed regular file for a repo-relative
// slash path, if present.
func (id CheckoutIdentity) LookupCommitted(relSlash string) (CommittedFile, bool) {
	clean, ok := cleanRelativeFilePath(relSlash)
	if !ok {
		return CommittedFile{}, false
	}
	for _, cf := range id.CommittedFiles {
		if cf.Path == clean {
			return cf, true
		}
	}
	return CommittedFile{}, false
}

func trackedModifications(root string) ([]string, error) {
	out, err := gitOutput(root, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		return nil, err
	}
	var paths []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		paths = append(paths, entry[3:])
		if entry[0] == 'R' || entry[0] == 'C' || entry[1] == 'R' || entry[1] == 'C' {
			i++ // rename/copy entries carry a second path field
		}
	}
	return paths, nil
}

// VerifyCheckout checks that root is the Git top-level directory for the
// expected remote at the expected full commit, with a readable tree and no
// tracked modifications. The returned identity is populated as far as
// observation allows even when verification fails, so callers can preserve
// Pinned as a revision/remote observation.
func VerifyCheckout(root, expectedRemote, expectedCommit string) (CheckoutIdentity, error) {
	id := CheckoutIdentity{
		Root:           filepath.Clean(root),
		ExpectedRemote: strings.TrimSpace(expectedRemote),
		ExpectedCommit: strings.ToLower(strings.TrimSpace(expectedCommit)),
	}
	var firstErr error
	fail := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}

	info, err := os.Stat(root)
	if err != nil {
		fail(fmt.Errorf("stat checkout %s: %w", root, err))
		return id, firstErr
	}
	if !info.IsDir() {
		fail(fmt.Errorf("checkout %s is not a directory", root))
		return id, firstErr
	}

	if top, err := gitOutput(root, "rev-parse", "--show-toplevel"); err != nil {
		fail(fmt.Errorf("checkout %s is not a git work tree: %w", root, err))
	} else if !samePath(strings.TrimSpace(top), root) {
		fail(fmt.Errorf("checkout %s is not the git top-level directory (top-level is %s)", root, strings.TrimSpace(top)))
	}
	if inside, err := gitOutput(root, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		fail(fmt.Errorf("checkout %s is not inside a git work tree", root))
	}

	if head, err := gitOutput(root, "rev-parse", "HEAD"); err != nil {
		fail(fmt.Errorf("checkout %s has no HEAD: %w", root, err))
	} else {
		id.ActualCommit = strings.ToLower(strings.TrimSpace(head))
	}

	if remote, err := gitOutput(root, "remote", "get-url", "origin"); err == nil {
		id.ActualRemote = strings.TrimSpace(remote)
	} else if remote, err2 := gitOutput(root, "config", "--get", "remote.origin.url"); err2 == nil {
		id.ActualRemote = strings.TrimSpace(remote)
	}
	id.RemoteMatches = CanonicalRemote(id.ActualRemote) != "" && CanonicalRemote(id.ActualRemote) == CanonicalRemote(id.ExpectedRemote)
	id.Pinned = id.ExpectedCommit != "" && id.ActualCommit == id.ExpectedCommit && id.RemoteMatches

	if id.ActualCommit != "" {
		if _, err := gitOutput(root, "rev-parse", "--verify", id.ActualCommit+"^{tree}"); err != nil {
			fail(fmt.Errorf("checkout %s has an incomplete tree at %s", root, id.ActualCommit))
		}
		if files, err := CommittedRegularFiles(root, id.ActualCommit); err != nil {
			fail(fmt.Errorf("enumerate committed files in %s: %w", root, err))
		} else {
			id.CommittedFiles = files
		}
		if mods, err := trackedModifications(root); err != nil {
			fail(fmt.Errorf("status of checkout %s: %w", root, err))
		} else {
			id.TrackedModifications = mods
			if len(mods) > 0 {
				fail(fmt.Errorf("checkout %s has tracked modifications: %s", root, strings.Join(mods, ", ")))
			}
		}
	}

	if id.ExpectedRemote == "" || id.ExpectedCommit == "" {
		fail(fmt.Errorf("empty expected remote or commit for checkout %s", root))
	} else {
		if !isHexCommit(id.ExpectedCommit) {
			fail(fmt.Errorf("expected commit %q is not a full commit hash", id.ExpectedCommit))
		}
		if !id.RemoteMatches {
			fail(fmt.Errorf("checkout %s remote %q does not match expected %q", root, id.ActualRemote, id.ExpectedRemote))
		}
		if id.ActualCommit != id.ExpectedCommit {
			fail(fmt.Errorf("checkout %s HEAD %s does not match expected commit %s", root, id.ActualCommit, id.ExpectedCommit))
		}
	}

	id.Verified = firstErr == nil
	return id, firstErr
}

// ReadCommittedFile reads a regular blob from commit below root, bounded by
// maxBytes. Symlink and gitlink entries are not readable regular blobs.
func ReadCommittedFile(root, commit, relSlash string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("negative byte limit %d", maxBytes)
	}
	cleanRel, ok := cleanRelativeFilePath(relSlash)
	if !ok {
		return nil, fmt.Errorf("invalid relative source path %q", relSlash)
	}
	files, err := CommittedRegularFiles(root, commit)
	if err != nil {
		return nil, err
	}
	var target *CommittedFile
	for i := range files {
		if files[i].Path == cleanRel {
			target = &files[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%q is not a committed regular file at %s", cleanRel, commit)
	}
	if target.Size >= 0 && target.Size > maxBytes {
		return nil, fmt.Errorf("committed file %q exceeds %d byte limit", cleanRel, maxBytes)
	}
	cmd := exec.Command("git", "-C", root, "cat-file", "blob", target.SHA)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	if readErr != nil || int64(len(data)) > maxBytes {
		// Git may be blocked writing the rest of an oversized blob to a
		// full pipe; terminate it (and close the pipe) before waiting,
		// otherwise Wait would hang on a producer that can never finish.
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = stdout.Close()
		_ = cmd.Wait()
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("committed file %q exceeds %d byte limit", cleanRel, maxBytes)
		}
		return nil, readErr
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		return nil, fmt.Errorf("git cat-file blob %s: %w", target.SHA, waitErr)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("committed file %q exceeds %d byte limit", cleanRel, maxBytes)
	}
	if target.Size >= 0 && int64(len(data)) != target.Size {
		return nil, fmt.Errorf("committed file %q truncated: read %d of %d bytes", cleanRel, len(data), target.Size)
	}
	return data, nil
}

func verifyCommittedWorktreeFile(root string, cf CommittedFile) error {
	f, err := OpenRegularSource(root, cf.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if cf.Size >= 0 && info.Size() != cf.Size {
		return fmt.Errorf("worktree file %q size %d does not match committed blob size %d", cf.Path, info.Size(), cf.Size)
	}
	var hasher hash.Hash
	if len(cf.SHA) == 64 {
		hasher = sha256.New()
	} else {
		hasher = sha1.New()
	}
	if _, err := fmt.Fprintf(hasher, "blob %d\x00", info.Size()); err != nil {
		return err
	}
	if _, err := io.Copy(hasher, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); !strings.EqualFold(got, cf.SHA) {
		return fmt.Errorf("worktree file %q does not match committed blob %s", cf.Path, cf.SHA)
	}
	return nil
}

// VerifyWorktreeFile reports whether the worktree regular file for a
// committed entry still has exactly the committed bytes.
func (id CheckoutIdentity) VerifyWorktreeFile(cf CommittedFile) error {
	return verifyCommittedWorktreeFile(id.Root, cf)
}

// VerifyRegularFileMatchesCommitted checks the worktree file at relSlash
// below root against its blob in commit.
func VerifyRegularFileMatchesCommitted(root, commit, relSlash string) error {
	cleanRel, ok := cleanRelativeFilePath(relSlash)
	if !ok {
		return fmt.Errorf("invalid relative source path %q", relSlash)
	}
	files, err := CommittedRegularFiles(root, commit)
	if err != nil {
		return err
	}
	for _, cf := range files {
		if cf.Path == cleanRel {
			return verifyCommittedWorktreeFile(root, cf)
		}
	}
	return fmt.Errorf("%q is not a committed regular file at %s", cleanRel, commit)
}

// ExtractedSnippet is one output record from an extraction manifest.
type ExtractedSnippet struct {
	SourcePath string `json:"source_path"`
	OutputPath string `json:"output_path"`
	SHA256     string `json:"sha256"`
	Bytes      int    `json:"bytes"`
}

// ExtractedManifest mirrors the manifest written by real_corpus_extract.
type ExtractedManifest struct {
	Language       string             `json:"language"`
	Recipe         string             `json:"recipe"`
	Commit         string             `json:"commit"`
	ExtractedFiles int                `json:"extracted_files"`
	ExtractedBytes int64              `json:"extracted_bytes"`
	Snippets       []ExtractedSnippet `json:"snippets"`
}

// ValidateExtractedWitnesses validates .gts-extracted/<language>/manifest.json
// below root: source commit, recipe, output paths, sizes and hashes. Only
// snippets passing every check count; an arbitrary file with the right
// extension but no manifest entry never counts. matches, when non-nil,
// receives each snippet's repo-relative slash output path.
func ValidateExtractedWitnesses(root, language, expectedCommit, actualCommit string, matches func(relSlash string) bool) (count int, totalBytes int64, invalid bool) {
	dirRel := ".gts-extracted/" + language
	manifestRel := dirRel + "/manifest.json"
	data, err := ReadRegularSourceBounded(root, manifestRel, 16<<20)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, false
		}
		// Distinguish "no manifest" (including missing components) from a
		// present-but-unreadable manifest.
		if _, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(manifestRel))); os.IsNotExist(statErr) {
			return 0, 0, false
		}
		return 0, 0, true
	}
	var manifest ExtractedManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return 0, 0, true
	}
	invalid = false
	if manifest.Language != language || manifest.Recipe != language {
		invalid = true
	}
	if manifest.Commit == "" ||
		(expectedCommit != "" && !strings.EqualFold(manifest.Commit, expectedCommit)) ||
		(actualCommit != "" && !strings.EqualFold(manifest.Commit, actualCommit)) {
		invalid = true
	}
	if len(manifest.Snippets) == 0 {
		invalid = true
	}
	if manifest.ExtractedFiles != 0 && manifest.ExtractedFiles != len(manifest.Snippets) {
		invalid = true
	}
	if invalid {
		// Manifest-level identity (language, recipe, source commit) failed:
		// no snippet in this manifest is trusted evidence.
		return 0, 0, true
	}
	// Provenance: every counted snippet must be backed by a committed
	// input at the manifest commit. File recipes require SourcePath to
	// be a committed regular file whose worktree bytes still match the
	// blob; the gitcommit recipe requires SourcePath "git-log:<hash>"
	// naming a commit that is an ancestor of the manifest commit.
	var committedByPath map[string]CommittedFile
	var committedErr error
	committedLoaded := false
	ancestorCache := map[string]bool{}
	sourceProvenanceOK := func(sourcePath string) bool {
		if manifest.Recipe == "gitcommit" {
			hash, ok := strings.CutPrefix(sourcePath, "git-log:")
			if !ok || !isHexCommit(hash) {
				return false
			}
			if cached, seen := ancestorCache[hash]; seen {
				return cached
			}
			_, err := gitOutput(root, "merge-base", "--is-ancestor", hash, manifest.Commit)
			ancestorCache[hash] = err == nil
			return err == nil
		}
		clean, ok := cleanRelativeFilePath(sourcePath)
		if !ok {
			return false
		}
		if !committedLoaded {
			committedLoaded = true
			files, err := CommittedRegularFiles(root, manifest.Commit)
			committedErr = err
			if err == nil {
				committedByPath = make(map[string]CommittedFile, len(files))
				for _, cf := range files {
					committedByPath[cf.Path] = cf
				}
			}
		}
		if committedErr != nil {
			return false
		}
		cf, ok := committedByPath[clean]
		if !ok {
			return false
		}
		return verifyCommittedWorktreeFile(root, cf) == nil
	}
	seen := map[string]struct{}{}
	for _, snip := range manifest.Snippets {
		outRel, ok := cleanRelativeFilePath(snip.OutputPath)
		if !ok || (outRel != dirRel && !strings.HasPrefix(outRel, dirRel+"/")) || strings.HasSuffix(outRel, "/manifest.json") {
			invalid = true
			continue
		}
		if _, dup := seen[outRel]; dup {
			invalid = true
			continue
		}
		seen[outRel] = struct{}{}
		if matches != nil && !matches(outRel) {
			continue
		}
		if snip.Bytes < 0 || snip.SHA256 == "" {
			invalid = true
			continue
		}
		content, err := ReadRegularSourceBounded(root, outRel, int64(snip.Bytes))
		if err != nil || len(content) != snip.Bytes {
			invalid = true
			continue
		}
		sum := sha256.Sum256(content)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), snip.SHA256) {
			invalid = true
			continue
		}
		if !sourceProvenanceOK(snip.SourcePath) {
			invalid = true
			continue
		}
		count++
		totalBytes += int64(snip.Bytes)
	}
	return count, totalBytes, invalid
}
