//go:build docker_parity && !linux

package cgoharness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// mkdirAllDockerCacheHomeNoFollow is the portable (!linux) counterpart of
// the fd-relative Mkdirat/Openat implementation in
// docker_cache_home_nofollow_linux_test.go: syscall.Mkdirat and
// syscall.Openat do not exist on darwin, so the docker_parity tests would
// not compile there. It walks root -- starting from the same parent/base
// split as the Linux version, so the TempDir ancestor is not itself
// checked and may legitimately be a symlink -- and each sub one component
// at a time. An existing component must be a directory and not a symlink;
// a missing component is created with os.Mkdir at the same 0755 mode the
// Linux version uses and then Lstat-checked again. Ownership and mode
// policy are still enforced by the checkDockerCacheDir pre- and
// post-checks in prepareDockerCacheHome.
//
// This version checks then creates, so it is not race-free against
// another process swapping in a symlink between the Lstat and the Mkdir.
// The Linux fd-relative O_NOFOLLOW version is the one CI runs.
func mkdirAllDockerCacheHomeNoFollow(root string, uid int, subs []string) error {
	parent := filepath.Dir(root)
	base := filepath.Base(root)
	for _, sub := range subs {
		cur := parent
		components := append([]string{base}, strings.Split(sub, "/")...)
		for _, comp := range components {
			if comp == "" || comp == "." {
				continue
			}
			cur = filepath.Join(cur, comp)
			info, err := os.Lstat(cur)
			if err != nil {
				if !os.IsNotExist(err) {
					return fmt.Errorf("create docker cache home %s: component %q: %w", filepath.Join(root, sub), comp, err)
				}
				if err := os.Mkdir(cur, 0755); err != nil && !os.IsExist(err) {
					return fmt.Errorf("create docker cache home %s: component %q: %w", filepath.Join(root, sub), comp, err)
				}
				info, err = os.Lstat(cur)
				if err != nil {
					return fmt.Errorf("create docker cache home %s: component %q: %w", filepath.Join(root, sub), comp, err)
				}
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("create docker cache home %s: component %q is a symlink, refusing to traverse it", filepath.Join(root, sub), comp)
			}
			if !info.IsDir() {
				return fmt.Errorf("create docker cache home %s: component %q is not a directory", filepath.Join(root, sub), comp)
			}
		}
	}
	return nil
}
