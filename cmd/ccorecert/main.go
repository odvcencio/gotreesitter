// Command ccorecert writes internal/ccore/certified/gen.go from
// testdata/ccore_certificates.json. Run it from the repository root.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/odvcencio/gotreesitter/internal/ccore/certgen"
	"github.com/odvcencio/gotreesitter/internal/ccore/certgen/certlang"
)

func main() {
	certPath := flag.String("cert", "testdata/ccore_certificates.json", "path to ccore_certificates.json")
	outPath := flag.String("out", "internal/ccore/certified/gen.go", "output Go file path")
	check := flag.Bool("check", false, "check that out is up to date without modifying it")
	flag.Parse()

	if err := run(*certPath, *outPath, *check); err != nil {
		fmt.Fprintln(os.Stderr, "ccorecert:", err)
		os.Exit(1)
	}
}

func run(certPath, outPath string, check bool) error {
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return err
	}
	// The configuration hash comes from the loaded blob, not from the file.
	recs, err := certlang.Load(raw)
	if err != nil {
		return err
	}
	out, err := certgen.Render(recs)
	if err != nil {
		return err
	}
	if check {
		existing, err := os.ReadFile(outPath)
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, out) {
			return fmt.Errorf("%s is out of date; rerun without -check", outPath)
		}
		return nil
	}
	return writeFileAtomic(outPath, out)
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
