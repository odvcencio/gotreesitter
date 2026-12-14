//go:build docker_parity && linux

package cgoharness

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
)

// mkdirAllDockerCacheHomeNoFollow creates root and each sub directory
// component by fd-relative Mkdirat/Openat with O_NOFOLLOW, so a symlink
// swapped in after the pre-check is never traversed: Mkdirat on a symlink
// returns EEXIST (tolerated) but the following Openat with O_NOFOLLOW
// fails, so nothing is created under the symlink target. Each opened
// component is Fstat-checked for uid ownership and group/world-writable
// mode, the same policy as checkDockerCacheDir, but on the fd. The parent
// of root (the TempDir ancestor) is opened without O_NOFOLLOW because it
// may legitimately be a symlink on some systems.
func mkdirAllDockerCacheHomeNoFollow(root string, uid int, subs []string) error {
	parent := filepath.Dir(root)
	base := filepath.Base(root)
	for _, sub := range subs {
		curFd, err := syscall.Open(parent, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("create docker cache home %s: %w", filepath.Join(root, sub), err)
		}
		components := append([]string{base}, strings.Split(sub, "/")...)
		var failErr error
		for _, comp := range components {
			if comp == "" || comp == "." {
				continue
			}
			if err := syscall.Mkdirat(curFd, comp, 0755); err != nil && !errors.Is(err, syscall.EEXIST) {
				failErr = err
				break
			}
			nextFd, err := syscall.Openat(curFd, comp, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
			if err != nil {
				failErr = err
				break
			}
			var st syscall.Stat_t
			if err := syscall.Fstat(nextFd, &st); err != nil {
				_ = syscall.Close(nextFd)
				failErr = err
				break
			}
			if int(st.Uid) != uid {
				_ = syscall.Close(nextFd)
				failErr = fmt.Errorf("component %q owned by uid %d, want %d", comp, st.Uid, uid)
				break
			}
			if st.Mode&0o022 != 0 {
				_ = syscall.Close(nextFd)
				failErr = fmt.Errorf("component %q has group/world-writable mode %o, refusing to use it", comp, st.Mode&0o777)
				break
			}
			_ = syscall.Close(curFd)
			curFd = nextFd
		}
		_ = syscall.Close(curFd)
		if failErr != nil {
			return fmt.Errorf("create docker cache home %s: %w", filepath.Join(root, sub), failErr)
		}
	}
	return nil
}
