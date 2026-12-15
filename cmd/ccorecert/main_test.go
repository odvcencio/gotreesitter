package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupCertFiles(t *testing.T) (certPath, outPath string) {
	t.Helper()
	dir := t.TempDir()
	certPath = filepath.Join(dir, "ccore_certificates.json")
	outPath = filepath.Join(dir, "gen.go")
	// An empty record list renders the empty table and needs no
	// registered language, so the test stays hermetic.
	if err := os.WriteFile(certPath, []byte("[]\n"), 0o644); err != nil {
		t.Fatalf("write cert file: %v", err)
	}
	return certPath, outPath
}

func TestRunWrite(t *testing.T) {
	certPath, outPath := setupCertFiles(t)

	if err := run(certPath, outPath, false); err != nil {
		t.Fatalf("run write: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	if !strings.Contains(string(data), "var Blobs = map[[32]byte]Cert{}") {
		t.Fatalf("unexpected generated output:\n%s", data)
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat out: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("out perm = %04o, want 0644", perm)
	}
}

func TestRunCheckPass(t *testing.T) {
	certPath, outPath := setupCertFiles(t)

	if err := run(certPath, outPath, false); err != nil {
		t.Fatalf("run write: %v", err)
	}
	if err := run(certPath, outPath, true); err != nil {
		t.Fatalf("run -check on up-to-date out: %v", err)
	}
}

func TestRunCheckMismatch(t *testing.T) {
	certPath, outPath := setupCertFiles(t)

	if err := run(certPath, outPath, false); err != nil {
		t.Fatalf("run write: %v", err)
	}
	if err := os.WriteFile(outPath, []byte("stale\n"), 0o644); err != nil {
		t.Fatalf("corrupt out: %v", err)
	}
	if err := run(certPath, outPath, true); err == nil {
		t.Fatal("run -check on stale out: got nil error, want mismatch error")
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	if string(data) != "stale\n" {
		t.Fatalf("-check modified out: got %q, want %q", data, "stale\n")
	}
}
