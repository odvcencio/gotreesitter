package realcorpus

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadRegularSourceBounded(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) string {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("sub/keep.txt", "hello")

	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "linked.txt"), []byte("linked-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	link := func(target, rel string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	link("keep.txt", "sub/alias.txt")
	link(outsideFile, "external.txt")
	link(filepath.Join(root, "gone.txt"), "dangling.txt")
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if data, err := ReadRegularSourceBounded(root, "sub/keep.txt", 5); err != nil || string(data) != "hello" {
		t.Fatalf("exact-limit read = %q, %v", data, err)
	}
	if _, err := ReadRegularSourceBounded(root, "sub/keep.txt", 4); err == nil {
		t.Fatal("oversized read must fail")
	}
	for _, rel := range []string{"sub/alias.txt", "external.txt", "dangling.txt", "linkdir/linked.txt", "../outside.txt", "sub/../../outside.txt"} {
		if _, err := ReadRegularSourceBounded(root, rel, 1024); err == nil {
			t.Fatalf("rel %q must be rejected", rel)
		}
	}
	if _, err := ReadRegularSourceBounded(root, outsideFile, 1024); err == nil {
		t.Fatal("absolute path must be rejected")
	}
}

func TestWalkEligibleRelPath(t *testing.T) {
	cases := map[string]bool{
		"main.go":                   true,
		"src/main.go":               true,
		"build/main.go":             false,
		"src/build/main.go":         false,
		"target/debug/main.go":      false,
		"node_modules/pkg/index.js": false,
		".git/config":               false,
		"build":                     true, // a file named build is not a directory component
		"rebuild/main.go":           true,
	}
	for rel, want := range cases {
		if got := WalkEligibleRelPath(rel); got != want {
			t.Fatalf("WalkEligibleRelPath(%q) = %v, want %v", rel, got, want)
		}
	}
}
