package realcorpus

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// File describes a regular file accepted by the real-corpus traversal policy.
type File struct {
	Path string
	Size int64
}

// CleanSubdir validates and normalizes a lock-file subdirectory.
func CleanSubdir(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." {
		return "", true
	}
	clean := filepath.Clean(filepath.FromSlash(raw))
	if clean == "." || clean == "" || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	return clean, true
}

// cleanRelativeFilePath validates a slash-separated relative file path and
// returns it in slash form. Absolute paths, "." and ".." escapes are rejected.
func cleanRelativeFilePath(rel string) (string, bool) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if rel == "" || strings.HasPrefix(rel, "/") {
		return "", false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == "." || clean == "" || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

// checkContainedComponents rejects symlink and non-directory components below
// root for rel (slash form). The final component must satisfy wantDir.
func checkContainedComponents(root, relSlash string, wantDir bool) error {
	parts := strings.Split(relSlash, "/")
	cur := root
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid path component %q in %q", part, relSlash)
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlink component in contained path %q", relSlash)
		}
		last := i == len(parts)-1
		if last {
			if wantDir && !info.IsDir() {
				return fmt.Errorf("path %q is not a directory", relSlash)
			}
			if !wantDir && !info.Mode().IsRegular() {
				return fmt.Errorf("path %q is not a regular file", relSlash)
			}
		} else if !info.IsDir() {
			return fmt.Errorf("path component %q in %q is not a directory", part, relSlash)
		}
	}
	return nil
}

// ResolveContainedDir resolves subdir below root, rejecting escapes and any
// symlink component below root. An empty subdir resolves to root itself.
func ResolveContainedDir(root, subdir string) (string, error) {
	clean, ok := CleanSubdir(subdir)
	if !ok {
		return "", fmt.Errorf("invalid subdir %q escaping %q", subdir, root)
	}
	if clean == "" {
		info, err := os.Stat(root)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%q is not a directory", root)
		}
		return filepath.Clean(root), nil
	}
	if err := checkContainedComponents(root, filepath.ToSlash(clean), true); err != nil {
		return "", err
	}
	return filepath.Join(root, clean), nil
}

// OpenRegularSource opens rel below root after rejecting symlink components,
// non-regular targets and escaping paths. The caller closes the file.
func OpenRegularSource(root, rel string) (*os.File, error) {
	cleanRel, ok := cleanRelativeFilePath(rel)
	if !ok {
		return nil, fmt.Errorf("invalid relative source path %q", rel)
	}
	if err := checkContainedComponents(root, cleanRel, false); err != nil {
		return nil, err
	}
	openRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer openRoot.Close()
	f, err := openRoot.Open(filepath.FromSlash(cleanRel))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("path %q is not a regular file", rel)
	}
	return f, nil
}

// ReadRegularSourceBounded reads a contained regular file below root, reading
// at most maxBytes+1 bytes and failing when the file exceeds maxBytes.
func ReadRegularSourceBounded(root, rel string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("negative byte limit %d", maxBytes)
	}
	f, err := OpenRegularSource(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("source %q exceeds %d byte limit", rel, maxBytes)
	}
	return data, nil
}

// LooksTextRegularSource reports whether a contained regular file below root
// has a non-empty, NUL-free prefix. Unreadable or non-text files report false.
func LooksTextRegularSource(root, rel string) bool {
	f, err := OpenRegularSource(root, rel)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	if n == 0 {
		return false
	}
	for i := 0; i < n; i++ {
		if buf[i] == 0 {
			return false
		}
	}
	return true
}

// excludedWalkDirs are directory names the benchmark walker never
// descends into (see WalkMatchingFiles). Inventory counting of
// committed files must apply the same policy relative to the scan
// root, otherwise a checkout whose only matches live under build/
// would report files the benchmark cannot use.
var excludedWalkDirs = map[string]bool{
	".git": true, ".gradle": true, "bazel-bin": true, "bazel-out": true,
	"bazel-testlogs": true, "build": true, "node_modules": true, "target": true,
}

func excludedWalkDir(name string) bool { return excludedWalkDirs[name] }

// WalkEligibleRelPath reports whether a slash-separated repo-relative
// file path is eligible under the walk directory policy: no directory
// component of the path may be an excluded walk directory.
func WalkEligibleRelPath(relSlash string) bool {
	parts := strings.Split(relSlash, "/")
	for _, part := range parts[:len(parts)-1] {
		if excludedWalkDir(part) {
			return false
		}
	}
	return true
}

// WalkMatchingFiles walks root using the benchmark's directory and file policy.
// vendor and dist are intentionally eligible because generated and vendored
// sources are valid performance witnesses.
func WalkMatchingFiles(root string, matches func(relativePath string) bool, visit func(File) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if excludedWalkDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		relPath := path
		if rel, err := filepath.Rel(root, path); err == nil {
			relPath = rel
		}
		if !matches(relPath) {
			return nil
		}
		return visit(File{Path: path, Size: info.Size()})
	})
}
