// Command facadegen deterministically generates the thin public root facade
// files of package gotreesitter from internal/engine and internal/scanner
// using go/ast, go/types, and go/format.
//
// facadegen never compiles or imports the root gotreesitter package, so it can
// always regenerate the root facade from scratch and verify drift in CI via
// `go run ./cmd/facadegen -check`.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	write := flag.Bool("write", false, "write generated root facade files to disk")
	check := flag.Bool("check", false, "verify on-disk root facade files match generated output")
	root := flag.String("root", ".", "repository root directory")
	flag.Parse()

	if !*write && !*check {
		*check = true
	}
	if *write && *check {
		fmt.Fprintln(os.Stderr, "facadegen: -write and -check are mutually exclusive")
		os.Exit(2)
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := run(absRoot, *write); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root string, write bool) error {
	files, err := generateAll(root)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var mismatches []string
	for _, name := range names {
		want := files[name]
		dst := filepath.Join(root, name)
		if write {
			if err := writeFileAtomic(dst, want); err != nil {
				return fmt.Errorf("write %s: %w", name, err)
			}
			continue
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			mismatches = append(mismatches, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if !bytes.Equal(got, want) {
			mismatches = append(mismatches, fmt.Sprintf("%s differs (%d bytes on disk, %d bytes generated)", name, len(got), len(want)))
		}
	}
	if len(mismatches) > 0 {
		return fmt.Errorf("root facade out of date (run `go run ./cmd/facadegen -write`):\n  %s", strings.Join(mismatches, "\n  "))
	}
	if write {
		fmt.Printf("facadegen: wrote %d root facade files\n", len(names))
	} else {
		fmt.Printf("facadegen: %d root facade files up to date\n", len(names))
	}
	return nil
}

// writeFileAtomic writes data to dst atomically via a temporary file in the
// same directory, so a crash or error cannot leave a partially written dst.
func writeFileAtomic(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".facadegen-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
