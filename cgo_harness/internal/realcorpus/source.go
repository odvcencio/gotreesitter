package realcorpus

import (
	"bytes"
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
	// Commit is the commit the entry was enumerated from. The worktree
	// check needs it to reproduce Git's checkout of that commit.
	Commit string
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
		files = append(files, CommittedFile{Path: filepath.ToSlash(path), Mode: mode, SHA: sha, Size: size, Commit: commit})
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

// verifyCommittedWorktreeFile checks that the worktree file for cf holds the
// bytes of a pristine checkout of cf.Commit. Two byte sequences qualify:
// the committed blob itself (the raw bytes hash to cf.SHA), or exactly the
// bytes Git's checkout writes for that blob under the attributes committed
// at cf.Commit and this repository's configuration (eol, core.autocrlf,
// ident, working-tree-encoding, filter drivers). The second comparison runs
// only when the first fails, so a checkout without conversions starts no
// process. Neither comparison trusts git status.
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
	rawErr := worktreeMatchesBlob(f, info.Size(), cf)
	if rawErr == nil {
		return nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("%w (cannot rewind for the checkout-conversion check: %v)", rawErr, err)
	}
	if convErr := worktreeMatchesCheckoutConversion(root, cf, f, info.Size()); convErr != nil {
		return fmt.Errorf("%w; checkout-conversion check: %v", rawErr, convErr)
	}
	return nil
}

// worktreeMatchesBlob returns nil when the size bytes read from worktree
// are the committed blob cf.SHA.
func worktreeMatchesBlob(worktree io.Reader, size int64, cf CommittedFile) error {
	if cf.Size >= 0 && size != cf.Size {
		return fmt.Errorf("worktree file %q size %d does not match committed blob size %d", cf.Path, size, cf.Size)
	}
	var hasher hash.Hash
	if len(cf.SHA) == 64 {
		hasher = sha256.New()
	} else {
		hasher = sha1.New()
	}
	if _, err := fmt.Fprintf(hasher, "blob %d\x00", size); err != nil {
		return err
	}
	if _, err := io.Copy(hasher, worktree); err != nil {
		return err
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); !strings.EqualFold(got, cf.SHA) {
		return fmt.Errorf("worktree file %q does not match committed blob %s", cf.Path, cf.SHA)
	}
	return nil
}

// checkoutAttributePaths lists the .gitattributes paths Git consults for the
// repo-relative slash path rel: the root file, then one per parent directory.
func checkoutAttributePaths(rel string) []string {
	paths := []string{".gitattributes"}
	parts := strings.Split(rel, "/")
	dir := ""
	for _, part := range parts[:len(parts)-1] {
		dir += part + "/"
		paths = append(paths, dir+".gitattributes")
	}
	return paths
}

// writeCheckoutConversion writes, below a new temporary directory, the bytes
// Git's checkout produces for blob cf.SHA at cf.Path under the attributes
// committed at cf.Commit, and returns that file's path and a cleanup
// function. It builds a temporary index that holds only cf and the
// .gitattributes blobs of cf's parent directories at cf.Commit, then runs
// checkout-index against an empty work tree. Git reads attributes from the
// work tree first and from the index when the work tree has no file, so the
// empty work tree makes the commit the only in-tree attribute source;
// .gitattributes files in the real worktree are never read. The cost depends
// on the path depth, not on the size of the commit's tree. The checkout's own
// index and worktree are not touched. Every command predates Git 2.39.
func writeCheckoutConversion(root string, cf CommittedFile) (string, func(), error) {
	commit := strings.TrimSpace(cf.Commit)
	if commit == "" || strings.HasPrefix(commit, "-") {
		return "", nil, fmt.Errorf("committed file %q records no commit", cf.Path)
	}
	rel, ok := cleanRelativeFilePath(cf.Path)
	if !ok || rel != cf.Path || strings.Contains(rel, "\x00") {
		return "", nil, fmt.Errorf("committed path %q is not a clean relative path", cf.Path)
	}
	if (cf.Mode != "100644" && cf.Mode != "100755") || !isHexCommit(cf.SHA) {
		return "", nil, fmt.Errorf("committed file %q is not a regular blob entry (mode %q, id %q)", cf.Path, cf.Mode, cf.SHA)
	}
	tmp, err := os.MkdirTemp("", "gts-checkout-conversion-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	fail := func(err error) (string, func(), error) {
		cleanup()
		return "", nil, err
	}
	abs, err := filepath.Abs(tmp)
	if err != nil {
		return fail(err)
	}
	emptyWorktree := filepath.Join(abs, "worktree")
	outDir := filepath.Join(abs, "out")
	for _, dir := range []string{emptyWorktree, outDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return fail(err)
		}
	}
	// GIT_INDEX_FILE keeps every command below away from the checkout's own
	// index. GIT_LITERAL_PATHSPECS stops ls-tree from reading a directory
	// name such as ":(glob)x" as pathspec magic.
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(abs, "index"), "GIT_LITERAL_PATHSPECS=1")
	git := func(stdin []byte, args ...string) ([]byte, error) {
		argv := append([]string{"-C", root, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false"}, args...)
		cmd := exec.Command("git", argv...)
		cmd.Env = env
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
	lsArgs := append([]string{"ls-tree", "-z", "--full-tree", commit, "--"}, checkoutAttributePaths(rel)...)
	listing, err := git(nil, lsArgs...)
	if err != nil {
		return fail(err)
	}
	var indexInfo bytes.Buffer
	for _, entry := range strings.Split(string(listing), "\x00") {
		if entry == "" {
			continue
		}
		meta, path, found := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return fail(fmt.Errorf("unexpected ls-tree entry %q", entry))
		}
		// A tree or gitlink named .gitattributes carries no attributes. The
		// target's own entry is written below from cf.
		if fields[1] != "blob" || path == rel {
			continue
		}
		fmt.Fprintf(&indexInfo, "%s %s\t%s\x00", fields[0], fields[2], path)
	}
	fmt.Fprintf(&indexInfo, "%s %s\t%s\x00", cf.Mode, cf.SHA, rel)
	if _, err := git(indexInfo.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return fail(err)
	}
	if _, err := git(nil, "--work-tree="+emptyWorktree, "checkout-index", "--prefix="+outDir+"/", "--", rel); err != nil {
		return fail(err)
	}
	return filepath.Join(outDir, filepath.FromSlash(rel)), cleanup, nil
}

// worktreeMatchesCheckoutConversion returns nil when the worktreeSize bytes
// read from worktree equal, byte for byte, what Git's checkout writes for cf.
func worktreeMatchesCheckoutConversion(root string, cf CommittedFile, worktree io.Reader, worktreeSize int64) error {
	path, cleanup, err := writeCheckoutConversion(root, cf)
	if err != nil {
		return err
	}
	defer cleanup()
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("checkout output for %q is not a regular file", cf.Path)
	}
	if info.Size() != worktreeSize {
		return fmt.Errorf("worktree file %q size %d does not match checkout output size %d for blob %s", cf.Path, worktreeSize, info.Size(), cf.SHA)
	}
	converted, err := os.Open(path)
	if err != nil {
		return err
	}
	defer converted.Close()
	equal, err := readersEqual(worktree, converted)
	if err != nil {
		return err
	}
	if !equal {
		return fmt.Errorf("worktree file %q does not match checkout output for blob %s", cf.Path, cf.SHA)
	}
	return nil
}

// readersEqual reports whether a and b yield the same bytes.
func readersEqual(a, b io.Reader) (bool, error) {
	bufA := make([]byte, 64<<10)
	bufB := make([]byte, 64<<10)
	for {
		nA, errA := io.ReadFull(a, bufA)
		nB, errB := io.ReadFull(b, bufB)
		endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		if errA != nil && !endA {
			return false, errA
		}
		if errB != nil && !endB {
			return false, errB
		}
		if nA != nB || !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false, nil
		}
		if endA || endB {
			return endA && endB, nil
		}
	}
}

// VerifyWorktreeFile reports whether the worktree regular file for a
// committed entry holds the committed bytes, or exactly the bytes Git's
// checkout writes for them at the entry's commit.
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
	// fileProvenance caches the worktree check per clean source path for
	// this call, so a source with many snippets is verified once.
	fileProvenance := map[string]bool{}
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
		if cached, seen := fileProvenance[clean]; seen {
			return cached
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
		verified := ok && verifyCommittedWorktreeFile(root, cf) == nil
		fileProvenance[clean] = verified
		return verified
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
