//go:build docker_parity

package cgoharness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDockerParityNoRepositoryWideOwnershipRepair guards the removal of the
// old find/chown repair pipeline: the primary container runs as the host
// identity and its only writable mounts are the checkout itself and the
// exclusively scoped cache home, so no recursive ownership pass over the
// repository is needed or generated.
func TestDockerParityNoRepositoryWideOwnershipRepair(t *testing.T) {
	opts := containerOpts{
		RepoRoot:  "/repo",
		RunRegex:  "^TestParityFreshParse$",
		CacheHome: "/host-cache",
	}
	args := buildDockerRunArgs("parity-test-1", "img", opts, 1000, 1001, nil)
	joined := strings.Join(args, " ")
	for _, notWant := range []string{"chown", "find /workspace", "GTS_HOST_UID", "GTS_HOST_GID", "/root/.cache"} {
		if strings.Contains(joined, notWant) {
			t.Errorf("docker run args contain %q: %s", notWant, joined)
		}
	}
	if got := strings.Count(joined, ":/workspace"); got != 1 {
		t.Errorf("docker run args mount repo %d times, want 1: %s", got, joined)
	}

	cacheHome, err := prepareDockerCacheHome(os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cacheHome, os.TempDir()) {
		t.Errorf("cache home %q is not under host temp dir %q", cacheHome, os.TempDir())
	}
	for _, sub := range []string{".cache/go-build", "go/pkg/mod", "tmp"} {
		info, err := os.Stat(filepath.Join(cacheHome, sub))
		if err != nil || !info.IsDir() {
			t.Errorf("cache subdir %q: info=%v err=%v", sub, info, err)
		}
	}
}
