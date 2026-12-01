package grammarpatch

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// StageWritableCopy copies srcDir into dstDir with owner-writable permissions
// so patches and parser regeneration never mutate a read-only checkout mount
// and temporary copies can always be cleaned up.
func StageWritableCopy(srcDir, dstDir string) error {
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
