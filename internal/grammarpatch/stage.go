package grammarpatch

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// StageWritableCopy copies srcDir into dstDir with owner-writable permissions
// so patches and parser regeneration never mutate a read-only checkout mount
// and temporary copies can always be cleaned up.
func StageWritableCopy(srcDir, dstDir string) error {
	srcResolved, err := resolveStagePath(srcDir)
	if err != nil {
		return fmt.Errorf("resolve source dir %s: %w", srcDir, err)
	}
	dstResolved, err := resolveStagePath(dstDir)
	if err != nil {
		return fmt.Errorf("resolve stage dir %s: %w", dstDir, err)
	}
	if isPathWithin(dstResolved, srcResolved) || isPathWithin(srcResolved, dstResolved) {
		return fmt.Errorf("stage dir %s overlaps source dir %s", dstDir, srcDir)
	}
	if err := os.RemoveAll(dstDir); err != nil {
		return fmt.Errorf("clean stage dir %s: %w", dstDir, err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("create stage dir %s: %w", dstDir, err)
	}
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case mode.IsDir():
			return os.MkdirAll(target, (mode.Perm()|0o700)&0o777)
		case mode.IsRegular():
			return copyWritableFile(path, target, (mode.Perm()|0o600)&0o777)
		default:
			return nil
		}
	})
}

func copyWritableFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// resolveStagePath returns the absolute form of p with symlinks evaluated
// for the parts that exist, so overlapping-resource checks compare real paths.
func resolveStagePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	// Evaluate the longest existing ancestor and re-join the rest.
	rest := []string{}
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			parts := append([]string{resolved}, rest...)
			return filepath.Join(parts...), nil
		}
		cur = parent
	}
	return abs, nil
}

// isPathWithin reports whether path is dir itself or inside dir.
func isPathWithin(path, dir string) bool {
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
