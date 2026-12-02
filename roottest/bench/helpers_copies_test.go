package bench_test

import (
	"os"
	"path/filepath"
)

// repoRootPath joins elements onto the module root, found by walking up from
// the working directory to go.mod. Tests moved out of the root directory use
// it to reach files that stay at the root.
func repoRootPath(elem ...string) string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(append([]string{dir}, elem...)...)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("go.mod not found above working directory")
		}
		dir = parent
	}
}
