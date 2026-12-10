package grammarpatch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageWritableCopyRejectsOverlappingDirs(t *testing.T) {
	for _, tc := range []struct {
		name string
		dst  func(root, src string) string
	}{
		{"dst equals src", func(root, src string) string { return src }},
		{"dst inside src", func(root, src string) string { return filepath.Join(src, "staged") }},
		{"src inside dst", func(root, src string) string { return root }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "src")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			keep := filepath.Join(src, "keep.txt")
			if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := StageWritableCopy(src, tc.dst(root, src)); err == nil {
				t.Fatalf("StageWritableCopy(src, %s) returned nil error", tc.dst(root, src))
			}
			got, err := os.ReadFile(keep)
			if err != nil {
				t.Fatalf("source file missing after rejected staging: %v", err)
			}
			if string(got) != "keep\n" {
				t.Fatalf("source file = %q, want %q", got, "keep\n")
			}
		})
	}
}
