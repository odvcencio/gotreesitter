package realcorpus

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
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

var gitOutput = func(root string, args ...string) (string, error) {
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

// committedRegularFilesCalls counts CommittedRegularFiles enumerations;
// tests read it through CommittedRegularFilesCallCount to prove a caller
// lists a commit tree only once.
var committedRegularFilesCalls atomic.Int64

// CommittedRegularFilesCallCount returns how many times
// CommittedRegularFiles has enumerated a commit tree so far.
func CommittedRegularFilesCallCount() int64 {
	return committedRegularFilesCalls.Load()
}

// CommittedRegularFiles enumerates regular blobs (modes 100644/100755) in the
// tree of commit using NUL-delimited ls-tree output. Symlink (120000) and
// gitlink (160000) entries are excluded.
func CommittedRegularFiles(root, commit string) ([]CommittedFile, error) {
	commit = strings.TrimSpace(commit)
	if commit == "" || strings.HasPrefix(commit, "-") {
		return nil, fmt.Errorf("invalid commit %q", commit)
	}
	committedRegularFilesCalls.Add(1)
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
	return readCommittedBlob(root, *target, maxBytes)
}

func readCommittedBlob(root string, target CommittedFile, maxBytes int64) ([]byte, error) {
	cleanRel := target.Path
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

// committedBlobBatch reads many blobs through one `git cat-file --batch`
// process. A refused blob (oversized, wrong object, or header mismatch)
// has its payload discarded so the stream stays in sync for later files; a
// protocol desync marks the batch broken and kills the process.
type committedBlobBatch struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *bytes.Buffer
	broken bool
	done   bool
}

// CommittedBlobBatch is the exported name for committedBlobBatch, so a
// caller outside this package can read many committed blobs through one
// `git cat-file --batch` process using the CommittedFile records it
// already holds, without re-listing the commit tree per file.
type CommittedBlobBatch = committedBlobBatch

// StartCommittedBlobBatch starts a CommittedBlobBatch process for root.
// The caller must Close it.
func StartCommittedBlobBatch(root string) (*CommittedBlobBatch, error) {
	return startCommittedBlobBatch(root)
}

// ReadBlob reads the blob recorded by cf, bounded by maxBytes, through
// the batch process. It keeps the size and object-ID checks of the
// batch reader: cf.Size and the returned object must match cf.SHA.
func (b *committedBlobBatch) ReadBlob(cf CommittedFile, maxBytes int64) ([]byte, error) {
	return b.readBlob(cf, maxBytes)
}

var startCommittedBlobBatch = func(root string) (*committedBlobBatch, error) {
	cmd := exec.Command("git", "-C", root, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	return &committedBlobBatch{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout), stderr: stderr}, nil
}

func (b *committedBlobBatch) killAndWait() {
	b.broken = true
	if b.done {
		return
	}
	b.done = true
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	if b.cmd != nil {
		_ = b.cmd.Wait()
	}
}

func (b *committedBlobBatch) Close() error {
	if b.done {
		return nil
	}
	b.done = true
	if b.stdin != nil {
		_ = b.stdin.Close()
	}
	if b.cmd == nil {
		return nil
	}
	if err := b.cmd.Wait(); err != nil {
		if msg := strings.TrimSpace(b.stderr.String()); msg != "" {
			return fmt.Errorf("git cat-file --batch: %s: %w", msg, err)
		}
		return fmt.Errorf("git cat-file --batch: %w", err)
	}
	return nil
}

func (b *committedBlobBatch) readBlob(cf CommittedFile, maxBytes int64) ([]byte, error) {
	if b.broken || b.done {
		return nil, fmt.Errorf("committed blob batch is broken")
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("negative byte limit %d", maxBytes)
	}
	if cf.Size >= 0 && cf.Size > maxBytes {
		return nil, fmt.Errorf("committed file %q exceeds %d byte limit", cf.Path, maxBytes)
	}
	if !isHexCommit(cf.SHA) {
		return nil, fmt.Errorf("committed file %q has invalid blob id %q", cf.Path, cf.SHA)
	}
	if _, err := io.WriteString(b.stdin, cf.SHA+"\n"); err != nil {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	header, err := b.stdout.ReadString('\n')
	if err != nil {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	fields := strings.Fields(strings.TrimRight(header, "\n"))
	if len(fields) == 2 && fields[1] == "missing" {
		if !strings.EqualFold(fields[0], cf.SHA) {
			b.killAndWait()
			return nil, fmt.Errorf("git cat-file --batch: missing report for %s, want %s", fields[0], cf.SHA)
		}
		return nil, fmt.Errorf("committed file %q missing at %s", cf.Path, cf.SHA)
	}
	if len(fields) != 3 {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: invalid header %q", strings.TrimSpace(header))
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: invalid size in header %q", strings.TrimSpace(header))
	}
	if size > maxBytes || !strings.EqualFold(fields[0], cf.SHA) || fields[1] != "blob" {
		if _, err := io.CopyN(io.Discard, b.stdout, size); err != nil {
			b.killAndWait()
			return nil, fmt.Errorf("git cat-file --batch: discarding payload: %w", err)
		}
		lf, err := b.stdout.ReadByte()
		if err != nil {
			b.killAndWait()
			return nil, fmt.Errorf("git cat-file --batch: discarding payload terminator: %w", err)
		}
		if lf != '\n' {
			b.killAndWait()
			return nil, fmt.Errorf("git cat-file --batch: payload terminator %q, want newline", lf)
		}
		if !strings.EqualFold(fields[0], cf.SHA) {
			return nil, fmt.Errorf("git cat-file --batch: object %s does not match requested blob %s for %q", fields[0], cf.SHA, cf.Path)
		}
		if fields[1] != "blob" {
			return nil, fmt.Errorf("committed file %q is a %s, not a blob", cf.Path, fields[1])
		}
		return nil, fmt.Errorf("committed file %q exceeds %d byte limit", cf.Path, maxBytes)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(b.stdout, data); err != nil {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: reading blob: %w", err)
	}
	lf, err := b.stdout.ReadByte()
	if err != nil {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: reading payload terminator: %w", err)
	}
	if lf != '\n' {
		b.killAndWait()
		return nil, fmt.Errorf("git cat-file --batch: payload terminator %q, want newline", lf)
	}
	if cf.Size >= 0 && size != cf.Size {
		return nil, fmt.Errorf("committed file %q truncated: read %d of %d bytes", cf.Path, size, cf.Size)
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

// Byte budget for decodeWitnessManifest: a fixed base for the top-level
// fields (including unknown fields such as repo_path and output_dir that
// real_corpus_extract writes) plus a per-snippet allowance for each of the
// `limit` snippets the caller permits.
var (
	witnessManifestBaseBytes    int64 = 64 << 10
	witnessManifestSnippetBytes int64 = 16 << 10
)

// Decode the snippets one at a time so a manifest cannot allocate an
// arbitrarily long slice for a directory with only a few output files.
func decodeWitnessManifest(r io.Reader, limit int) (ExtractedManifest, bool) {
	var m ExtractedManifest
	budget := witnessManifestBaseBytes
	if budget < 0 {
		budget = 0
	}
	if limit > 0 && witnessManifestSnippetBytes > 0 {
		if int64(limit) > (math.MaxInt64-budget)/witnessManifestSnippetBytes {
			budget = math.MaxInt64
		} else {
			budget += int64(limit) * witnessManifestSnippetBytes
		}
	}
	dec := json.NewDecoder(io.LimitReader(r, budget))
	take := func(want json.Delim) bool { tok, err := dec.Token(); return err == nil && tok == want }
	if !take('{') {
		return m, false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return m, false
		}
		var dst any
		switch key {
		case "language":
			dst = &m.Language
		case "recipe":
			dst = &m.Recipe
		case "commit":
			dst = &m.Commit
		case "extracted_files":
			dst = &m.ExtractedFiles
		case "extracted_bytes":
			dst = &m.ExtractedBytes
		case "snippets":
			if m.Snippets != nil || !take('[') {
				return m, false
			}
			m.Snippets = []ExtractedSnippet{}
			for dec.More() {
				var snippet ExtractedSnippet
				if len(m.Snippets) >= limit || dec.Decode(&snippet) != nil {
					return m, false
				}
				m.Snippets = append(m.Snippets, snippet)
			}
			if !take(']') {
				return m, false
			}
			continue
		default:
			dst = new(json.RawMessage)
		}
		if dec.Decode(dst) != nil {
			return m, false
		}
	}
	if !take('}') {
		return m, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return m, false
	}
	// io.LimitReader stops at budget, so Token can report EOF while r
	// still holds unread bytes. Drain the buffered remainder plus the
	// rest of r, accepting only JSON whitespace until EOF, with no
	// limit on the length of a whitespace-only tail; any other byte
	// or a read error rejects the manifest.
	rest := io.MultiReader(dec.Buffered(), r)
	buf := make([]byte, 32<<10)
	for {
		n, err := rest.Read(buf)
		for _, b := range buf[:n] {
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
				return m, false
			}
		}
		if err == io.EOF {
			return m, true
		}
		if err != nil {
			return m, false
		}
	}
}

// ValidateExtractedWitnesses validates .gts-extracted/<language>/manifest.json
// below root: source commit, recipe, output paths, sizes and hashes. Only
// snippets passing every check count; an arbitrary file with the right
// extension but no manifest entry never counts. matches, when non-nil,
// receives each snippet's repo-relative slash output path.
func ValidateExtractedWitnesses(root, language, expectedCommit, actualCommit string, matches func(relSlash string) bool) (count int, totalBytes int64, invalid bool) {
	dirRel := ".gts-extracted/" + language
	manifestRel := dirRel + "/manifest.json"
	f, err := OpenRegularSource(root, manifestRel)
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
	defer f.Close()
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dirRel)))
	if err != nil {
		return 0, 0, true
	}
	limit := 0
	for _, entry := range entries {
		if entry.Name() != "manifest.json" && entry.Type().IsRegular() {
			limit++
		}
	}
	manifest, ok := decodeWitnessManifest(f, limit)
	if !ok {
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
	if !isHexCommit(manifest.Commit) {
		return 0, 0, true
	}
	outputs := map[string]map[[32]byte]bool{}
	remember := func(snip Snippet) {
		if outputs[snip.SourcePath] == nil {
			outputs[snip.SourcePath] = map[[32]byte]bool{}
		}
		outputs[snip.SourcePath][sha256.Sum256(NormalizeSnippetBytes(snip.Content))] = true
	}
	committed := map[string]CommittedFile{}
	if language == "gitcommit" {
		wanted := map[string]map[[32]byte]bool{}
		for _, snip := range manifest.Snippets {
			raw, err := hex.DecodeString(snip.SHA256)
			if err != nil || len(raw) != 32 {
				continue
			}
			var sum [32]byte
			copy(sum[:], raw)
			if wanted[snip.SourcePath] == nil {
				wanted[snip.SourcePath] = map[[32]byte]bool{}
			}
			wanted[snip.SourcePath][sum] = true
		}
		err := forEachGitCommitSnippet(root, manifest.Commit, func(snip Snippet) error {
			sum := sha256.Sum256(NormalizeSnippetBytes(snip.Content))
			if wanted[snip.SourcePath][sum] {
				remember(snip)
			}
			return nil
		})
		if err != nil {
			return 0, 0, true
		}
	} else {
		files, err := CommittedRegularFiles(root, manifest.Commit)
		if err != nil {
			return 0, 0, true
		}
		for _, cf := range files {
			committed[cf.Path] = cf
		}
		if sourceRoot := RecipeSourceRoot(language); sourceRoot != "" {
			hasSourceRoot := false
			for p := range committed {
				if strings.HasPrefix(p, sourceRoot+"/") {
					hasSourceRoot = true
					break
				}
			}
			if hasSourceRoot {
				for p := range committed {
					if !strings.HasPrefix(p, sourceRoot+"/") {
						delete(committed, p)
					}
				}
			}
		}
	}
	var blobs *committedBlobBatch
	var blobsErr error
	defer func() {
		if blobs != nil {
			_ = blobs.Close()
		}
	}()
	sourceProvenanceOK := func(path string, sum [32]byte) bool {
		if known, ok := outputs[path]; ok {
			return known[sum]
		}
		outputs[path] = nil
		cf, ok := committed[path]
		if !ok || cf.Size < 0 || verifyCommittedWorktreeFile(root, cf) != nil {
			return false
		}
		if blobs == nil && blobsErr == nil {
			blobs, blobsErr = startCommittedBlobBatch(root)
		}
		if blobsErr != nil {
			return false
		}
		data, err := blobs.readBlob(cf, cf.Size)
		if err != nil {
			return false
		}
		for _, snip := range FileSnippets(language, path, data) {
			remember(snip)
		}
		return outputs[path][sum]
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
		if !sourceProvenanceOK(snip.SourcePath, sum) {
			invalid = true
			continue
		}
		count++
		totalBytes += int64(snip.Bytes)
	}
	return count, totalBytes, invalid
}

// Snippet is one recipe result before newline normalization.
type Snippet struct {
	SourcePath, SourceID string
	Content              []byte
}

// gitLogStream is a readable git-log stream that can be waited on or killed.
type gitLogStream interface {
	io.Reader
	Wait() error
	Kill()
}

type gitLogProcess struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr *bytes.Buffer
	args   []string
}

func (p *gitLogProcess) Read(b []byte) (int, error) { return p.stdout.Read(b) }

func (p *gitLogProcess) Wait() error {
	err := p.cmd.Wait()
	if err != nil {
		if msg := strings.TrimSpace(p.stderr.String()); msg != "" {
			return fmt.Errorf("git %s: %s", strings.Join(p.args, " "), msg)
		}
		return fmt.Errorf("git %s: %w", strings.Join(p.args, " "), err)
	}
	return nil
}

func (p *gitLogProcess) Kill() {
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

var openGitLogStream = func(repo, commit string) (gitLogStream, error) {
	args := []string{"log", "-z", "--format=%H%x00%B", commit, "--"}
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &gitLogProcess{cmd: cmd, stdout: stdout, stderr: stderr, args: args}, nil
}

func forEachGitCommitSnippet(repo, commit string, emit func(Snippet) error) error {
	if !isHexCommit(commit) {
		return fmt.Errorf("invalid commit %q", commit)
	}
	stream, err := openGitLogStream(repo, commit)
	if err != nil {
		return err
	}
	abort := func(err error) error {
		stream.Kill()
		_ = stream.Wait()
		return err
	}
	reader := bufio.NewReader(stream)
	for {
		hashField, err := reader.ReadBytes(0)
		if err == io.EOF {
			if len(hashField) == 0 {
				break
			}
			return abort(fmt.Errorf("invalid git log record"))
		}
		if err != nil {
			return abort(err)
		}
		hash := string(bytes.TrimSuffix(hashField, []byte{0}))
		if !isHexCommit(hash) {
			return abort(fmt.Errorf("invalid git log record"))
		}
		bodyField, bodyErr := reader.ReadBytes(0)
		final := false
		if bodyErr == io.EOF {
			final = true
		} else if bodyErr != nil {
			return abort(bodyErr)
		}
		body := bytes.TrimSuffix(bodyField, []byte{0})
		content := bytes.TrimSpace(body)
		if len(content) >= 3 {
			if err := emit(Snippet{SourcePath: "git-log:" + hash, SourceID: hash, Content: content}); err != nil {
				return abort(err)
			}
		}
		if final {
			break
		}
	}
	return stream.Wait()
}

// GitCommitSnippets lists reachable commits and their messages in one traversal.
// NUL separators keep ordinary message punctuation distinct from record boundaries.
func GitCommitSnippets(repo, commit string) ([]Snippet, error) {
	var out []Snippet
	err := forEachGitCommitSnippet(repo, commit, func(snip Snippet) error {
		out = append(out, snip)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func RecipeExtensions(lang string) []string {
	switch lang {
	case "comment":
		return []string{".c", ".cc", ".cpp", ".h", ".hpp", ".js", ".jsx", ".ts", ".tsx", ".rs", ".go"}
	case "jsdoc":
		return []string{".js", ".jsx", ".ts", ".tsx"}
	case "doxygen":
		return []string{".c", ".cc", ".cpp", ".h", ".hh", ".hpp"}
	case "markdown_inline":
		return []string{".md", ".markdown"}
	case "git_rebase":
		return []string{".sh"}
	}
	return nil
}

// RecipeSourceRoot returns the repo-relative slash directory a recipe's
// sources are extracted from, or "" for the repository root. git_rebase
// sources live under t/ when the checkout has one.
func RecipeSourceRoot(lang string) string {
	switch lang {
	case "git_rebase":
		return "t"
	default:
		return ""
	}
}

func FileSnippets(lang, rel string, data []byte) []Snippet {
	if !slices.Contains(RecipeExtensions(lang), strings.ToLower(filepath.Ext(rel))) {
		return nil
	}
	for _, dir := range strings.Split(strings.ToLower(filepath.Dir(rel)), "/") {
		if excludedWalkDir(dir) || dir == ".gts-extracted" || dir == "vendor" || dir == "dist" {
			return nil
		}
	}
	var out []Snippet
	switch lang {
	case "git_rebase":
		if GitRebaseCorpusSourceFile(rel) {
			return ExtractGitRebaseHeredocs(rel, data)
		}
	case "markdown_inline":
		for i, para := range MarkdownInlineParagraphs(string(data)) {
			out = append(out, Snippet{rel, fmt.Sprintf("%05d", i), []byte(para)})
		}
	default:
		for _, c := range ScanCStyleComments(data) {
			body := c.Text
			if lang == "comment" {
				body = CleanPlainComment(body, c.Kind)
				if len(bytes.TrimSpace(body)) < 8 {
					continue
				}
			} else {
				trimmed := bytes.TrimSpace(body)
				if c.Kind != "block" || len(trimmed) < 12 || !(bytes.HasPrefix(trimmed, []byte("/**")) || lang == "doxygen" && bytes.HasPrefix(trimmed, []byte("/*!"))) {
					continue
				}
			}
			out = append(out, Snippet{rel, fmt.Sprintf("%08d", c.Start), body})
		}
	}
	return out
}

func NormalizeSnippetBytes(src []byte) []byte {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	src = bytes.TrimSpace(src)
	if len(src) == 0 || src[len(src)-1] != '\n' {
		src = append(src, '\n')
	}
	return src
}

type CommentBlock struct {
	Start int
	Kind  string
	Text  []byte
}

func ScanCStyleComments(src []byte) []CommentBlock {
	var out []CommentBlock
	for i := 0; i < len(src); {
		switch src[i] {
		case '\'', '"':
			i = skipQuoted(src, i, src[i])
		case '`':
			i = skipTemplate(src, i)
		case '/':
			if i+1 >= len(src) {
				i++
				continue
			}
			switch src[i+1] {
			case '/':
				start := i
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				out = append(out, CommentBlock{Start: start, Kind: "line", Text: append([]byte(nil), src[start:i]...)})
			case '*':
				start := i
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < len(src) {
					i += 2
					out = append(out, CommentBlock{Start: start, Kind: "block", Text: append([]byte(nil), src[start:i]...)})
				}
			default:
				i++
			}
		default:
			i++
		}
	}
	return out
}

func skipQuoted(src []byte, i int, quote byte) int {
	i++
	for i < len(src) {
		if src[i] == '\\' {
			i += 2
			continue
		}
		if src[i] == quote {
			return i + 1
		}
		if src[i] == '\n' && quote != '`' {
			return i + 1
		}
		i++
	}
	return i
}

func skipTemplate(src []byte, i int) int {
	i++
	for i < len(src) {
		if src[i] == '\\' {
			i += 2
			continue
		}
		if src[i] == '`' {
			return i + 1
		}
		i++
	}
	return i
}

func CleanPlainComment(raw []byte, kind string) []byte {
	text := string(raw)
	if kind == "line" {
		text = strings.TrimPrefix(text, "//")
		return []byte(strings.TrimSpace(text))
	}
	text = strings.TrimPrefix(text, "/*")
	text = strings.TrimSuffix(text, "*/")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "*")
		lines[i] = strings.TrimSpace(line)
	}
	return []byte(strings.TrimSpace(strings.Join(lines, "\n")))
}

var (
	unorderedListRE = regexp.MustCompile(`^[-+*]\s+`)
	orderedListRE   = regexp.MustCompile(`^\d+[.)]\s+`)
	taskMarkerRE    = regexp.MustCompile(`^\[[ xX]\]\s+`)
	tableRuleRE     = regexp.MustCompile(`^[\s|:-]+$`)
)

func MarkdownInlineParagraphs(src string) []string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []string
	var current []string
	inFence := false
	flush := func() {
		if len(current) == 0 {
			return
		}
		para := strings.Join(current, " ")
		para = strings.Join(strings.Fields(para), " ")
		if len(para) >= 3 {
			out = append(out, para)
		}
		current = current[:0]
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			flush()
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" || tableRuleRE.MatchString(trimmed) {
			flush()
			continue
		}
		if strings.HasPrefix(trimmed, "<!--") {
			flush()
			continue
		}
		trimmed = stripMarkdownBlockPrefix(trimmed)
		if trimmed == "" {
			flush()
			continue
		}
		current = append(current, trimmed)
	}
	flush()
	return out
}

func stripMarkdownBlockPrefix(line string) string {
	for strings.HasPrefix(line, ">") {
		line = strings.TrimSpace(strings.TrimPrefix(line, ">"))
	}
	for strings.HasPrefix(line, "#") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "#"))
	}
	line = unorderedListRE.ReplaceAllString(line, "")
	line = orderedListRE.ReplaceAllString(line, "")
	line = taskMarkerRE.ReplaceAllString(line, "")
	return strings.TrimSpace(line)
}

func GitRebaseCorpusSourceFile(path string) bool {
	base := strings.ToLower(filepath.Base(filepath.FromSlash(path)))
	return strings.Contains(base, "rebase")
}

func ExtractGitRebaseHeredocs(sourcePath string, src []byte) []Snippet {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	var out []Snippet
	for i := 0; i < len(lines); i++ {
		marker, stripTabs, ok := shellHeredocMarker(lines[i])
		if !ok {
			continue
		}
		start := i + 1
		var body []string
		for i++; i < len(lines); i++ {
			line := lines[i]
			cmp := line
			if stripTabs {
				cmp = strings.TrimLeft(cmp, "\t")
				line = strings.TrimLeft(line, "\t")
			}
			if strings.TrimSpace(cmp) == marker {
				break
			}
			body = append(body, line)
		}
		content := []byte(strings.Join(body, "\n"))
		if !LooksLikeGitRebaseTodo(content) {
			continue
		}
		out = append(out, Snippet{
			SourcePath: sourcePath,
			SourceID:   fmt.Sprintf("%08d", start+1),
			Content:    content,
		})
	}
	return out
}

func shellHeredocMarker(line string) (string, bool, bool) {
	idx := strings.Index(line, "<<")
	if idx < 0 {
		return "", false, false
	}
	rest := strings.TrimSpace(line[idx+2:])
	stripTabs := false
	if strings.HasPrefix(rest, "-") {
		stripTabs = true
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "-"))
	}
	if rest == "" {
		return "", false, false
	}
	if rest[0] == '\\' {
		rest = rest[1:]
	}
	if rest == "" {
		return "", false, false
	}
	if rest[0] == '\'' || rest[0] == '"' {
		quote := rest[0]
		rest = rest[1:]
		end := strings.IndexByte(rest, quote)
		if end < 0 {
			return "", false, false
		}
		rest = rest[:end]
	} else {
		rest = strings.Fields(rest)[0]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", false, false
	}
	return rest, stripTabs, true
}

func LooksLikeGitRebaseTodo(src []byte) bool {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	commands := map[string]struct{}{
		"b": {}, "break": {},
		"d": {}, "drop": {},
		"e": {}, "edit": {},
		"exec": {},
		"f":    {}, "fixup": {},
		"l": {}, "label": {},
		"m": {}, "merge": {},
		"p": {}, "pick": {},
		"r": {}, "reword": {},
		"reset": {},
		"s":     {}, "squash": {},
		"t": {}, "u": {},
		"update-ref": {},
		"x":          {},
	}
	commandLines := 0
	invalidLines := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		field := strings.Fields(line)[0]
		if _, ok := commands[field]; ok {
			commandLines++
			continue
		}
		invalidLines++
	}
	return commandLines > 0 && invalidLines == 0
}
