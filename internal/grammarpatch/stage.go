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
	if !filepath.IsAbs(srcResolved) {
		return fmt.Errorf("resolve source dir %s: resolved path %q is not absolute", srcDir, srcResolved)
	}
	if isPathWithin(dstResolved, srcResolved) || isPathWithin(srcResolved, dstResolved) {
		return fmt.Errorf("stage dir %s overlaps source dir %s", dstDir, srcDir)
	}
	if err := checkStageDestination(dstDir, dstResolved); err != nil {
		return err
	}
	// Validate source links before destroying any existing stage, so a
	// rejected source leaves the prior stage intact.
	if err := validateSourceLinks(srcResolved, dstResolved); err != nil {
		return fmt.Errorf("validate source dir %s: %w", srcDir, err)
	}
	// Operate on the resolved paths so the filesystem operations act on the
	// same directories the overlap guard checked.
	srcDir, dstDir = srcResolved, dstResolved
	if err := os.RemoveAll(dstDir); err != nil {
		return fmt.Errorf("clean stage dir %s: %w", dstDir, err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("create stage dir %s: %w", dstDir, err)
	}
	// Symlinks are created after the walk so that, on Windows, a link
	// to a directory the walk has not copied yet is still created as a
	// directory symlink: Go sets the directory flag only when the
	// target exists at creation time (FU-028).
	var pendingLinks []struct{ link, target string }
	walkErr := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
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
			stagedTarget, err := resolveSourceLink(srcDir, path)
			if err != nil {
				return err
			}
			relTarget, err := filepath.Rel(srcDir, stagedTarget)
			if err != nil {
				return err
			}
			// Rebase every source link to a relative path from the
			// staged link's directory to the corresponding staged
			// target, so writes through the staged link stay in
			// the stage. A link in the same directory keeps its
			// plain target name (e.g. "scanner.c").
			stagedLinkTarget := filepath.Join(dstDir, relTarget)
			link, err := filepath.Rel(filepath.Dir(target), stagedLinkTarget)
			if err != nil {
				return err
			}
			pendingLinks = append(pendingLinks, struct{ link, target string }{link: link, target: target})
			return nil
		case mode.IsDir():
			return os.MkdirAll(target, (mode.Perm()|0o700)&0o777)
		case mode.IsRegular():
			return copyWritableFile(path, target, (mode.Perm()|0o600)&0o777)
		default:
			return nil
		}
	})
	if walkErr != nil {
		return walkErr
	}
	for _, pending := range pendingLinks {
		if err := os.Symlink(pending.link, pending.target); err != nil {
			return err
		}
	}
	return nil
}

// checkStageDestination rejects destination forms whose removal would act
// on a directory other than the leaf the caller named: a final-component
// symlink (whose resolved target RemoveAll would delete), a "." or ".."
// final component (which names a parent directory), and any dangling
// symlink among the resolved components (whose target cannot be
// established). Symlinked ancestors that resolve to a real directory are
// fine; the overlap check already compared the resolved path.
func checkStageDestination(dstDir, dstResolved string) error {
	if !filepath.IsAbs(dstResolved) {
		return fmt.Errorf("stage dir %s: resolved path %q is not absolute", dstDir, dstResolved)
	}
	// Trim every platform separator: on Windows both '/' and '\' are
	// separators, and Lstat follows a final symlink whose name ends in
	// either, which would bypass the final-component check below.
	trimmed := strings.TrimRightFunc(dstDir, func(r rune) bool {
		return r <= 0xff && os.IsPathSeparator(byte(r))
	})
	if trimmed == "" {
		return fmt.Errorf("stage dir %s is unsafe to remove", dstDir)
	}
	leaf := filepath.Base(trimmed)
	if leaf == "." || leaf == ".." || leaf == string(filepath.Separator) {
		return fmt.Errorf("stage dir %s: final component %q does not name a plain leaf directory", dstDir, leaf)
	}
	info, err := os.Lstat(trimmed)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("stat stage dir %s: %w", dstDir, err)
		}
		// A genuine nonexistent leaf is absent; the resolved-path
		// scan below still catches dangling symlink ancestors.
	} else if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("stage dir %s is a symlink; refusing to remove its target", dstDir)
	}
	if filepath.Dir(dstResolved) == dstResolved {
		return fmt.Errorf("stage dir %s is unsafe to remove", dstDir)
	}
	// dstResolved has every existing ancestor evaluated, so any symlink
	// still present names a dangling target. Components after the first
	// nonexistent one cannot exist, so stop there.
	// Start from the volume root (e.g. `C:\` or a UNC share on Windows);
	// splitting the whole path would make the volume a child of `\`.
	dstVol := filepath.VolumeName(dstResolved)
	cur := dstVol + string(filepath.Separator)
	for _, part := range strings.Split(dstResolved[len(dstVol):], string(filepath.Separator)) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			return fmt.Errorf("stat stage dir %s: %w", dstDir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("stage dir %s resolves through dangling symlink %s; refusing to remove its target", dstDir, cur)
		}
	}
	return nil
}

// validateSourceLinks resolves every symlink in the source tree, rejecting
// links that escape the tree, dangle, or cycle, before anything is copied
// or any existing stage is destroyed. It also rejects links whose
// resolution traverses the stage dir: their final target can lie inside
// the source only through an intermediary in the prior stage (since
// removed), so the copy walk would fail after destroying that stage.
func validateSourceLinks(srcResolved, dstResolved string) error {
	var dstInfo os.FileInfo
	if info, err := os.Stat(dstResolved); err == nil {
		dstInfo = info
	} else if !os.IsNotExist(err) {
		return err
	}
	return filepath.WalkDir(srcResolved, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return nil
		}
		if _, err := resolveSourceLink(srcResolved, path); err != nil {
			return err
		}
		traverses, err := resolutionTraversesDir(path, dstResolved, dstInfo)
		if err != nil {
			return fmt.Errorf("resolve source symlink %s: %w", path, err)
		}
		if traverses {
			return fmt.Errorf("source symlink %s resolves through stage dir %s", path, dstResolved)
		}
		return nil
	})
}

// resolutionTraversesDir reports whether resolving path enters dir at any
// point. Components are resolved in filesystem order: symlinks are
// expanded as they are met and ".." pops the already-resolved prefix, so
// an intermediary link that points into dir (even one that later resolves
// back into the source) is detected, unlike a final-target-only check.
// dirInfo, when non-nil, identifies dir by identity (os.SameFile) in
// addition to spelling, so a case-variant or short-name alias of dir is
// still detected; the spelling check covers a dir that does not exist yet.
func resolutionTraversesDir(path, dir string, dirInfo os.FileInfo) (bool, error) {
	// Start from the volume root, as in checkStageDestination, so a
	// Windows path's volume is not joined under the bare separator.
	pathVol := filepath.VolumeName(path)
	resolved := pathVol + string(filepath.Separator)
	queue := strings.Split(path[len(pathVol):], string(filepath.Separator))
	expansions := 0
	for len(queue) > 0 {
		comp := queue[0]
		queue = queue[1:]
		switch comp {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			if isPathWithin(resolved, dir) {
				return true, nil
			}
			continue
		}
		candidate := filepath.Join(resolved, comp)
		if isPathWithin(candidate, dir) {
			return true, nil
		}
		info, err := os.Lstat(candidate)
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if dirInfo != nil && os.SameFile(info, dirInfo) {
				return true, nil
			}
			resolved = candidate
			continue
		}
		expansions++
		if expansions > 255 {
			return false, fmt.Errorf("too many levels of symbolic links resolving %s", path)
		}
		target, err := os.Readlink(candidate)
		if err != nil {
			return false, err
		}
		targetVol := filepath.VolumeName(target)
		targetRest := target[len(targetVol):]
		switch {
		case filepath.IsAbs(target):
			resolved = targetVol + string(filepath.Separator)
		case len(targetRest) > 0 && os.IsPathSeparator(targetRest[0]):
			// Rooted target without a volume (`\foo` on Windows):
			// it names a path on the link's own volume.
			resolved = filepath.VolumeName(resolved) + string(filepath.Separator)
		case targetVol != "":
			// Drive-relative target (`C:foo` on Windows): the base
			// directory on that drive is unknown here, so fail closed.
			return false, fmt.Errorf("drive-relative symlink target %q resolving %s", target, path)
		}
		// A relative target is read from the directory containing the
		// link; resolved is that directory with its own symlinks
		// already expanded, so only the target components (spliced
		// ahead of the remaining queue) still need processing.
		queue = append(strings.Split(targetRest, string(filepath.Separator)), queue...)
	}
	return false, nil
}

// resolveSourceLink returns the fully resolved target of the source symlink
// at path (following intermediary symlinks), requiring it to lie inside
// srcResolved. Dangling targets and cycles fail EvalSymlinks and are
// rejected, since their isolation cannot be proved.
func resolveSourceLink(srcResolved, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve source symlink %s: %w", path, err)
	}
	if !isPathWithin(resolved, srcResolved) {
		return "", fmt.Errorf("source symlink %s escapes source dir %s (resolves to %s)", path, srcResolved, resolved)
	}
	return resolved, nil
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
// The path is not cleaned before symlinks are evaluated: "link/.." must
// resolve in filesystem order (the parent of the link target), not lexically.
func resolveStagePath(p string) (string, error) {
	raw := p
	if !filepath.IsAbs(raw) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		raw = wd + string(filepath.Separator) + raw
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil {
		return resolved, nil
	}
	// Evaluate the longest existing prefix and re-join the rest, which names
	// components that do not exist yet.
	parts := strings.Split(raw, string(filepath.Separator))
	for i := len(parts) - 1; i > 0; i-- {
		prefix := strings.Join(parts[:i], string(filepath.Separator))
		if prefix == "" || prefix == filepath.VolumeName(raw) {
			prefix = filepath.VolumeName(raw) + string(filepath.Separator)
		}
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			continue
		}
		rest := parts[i:]
		for _, part := range rest {
			if part == ".." {
				return "", fmt.Errorf("path %s has \"..\" after a missing component", p)
			}
		}
		return filepath.Join(append([]string{resolved}, rest...)...), nil
	}
	return filepath.Clean(raw), nil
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
