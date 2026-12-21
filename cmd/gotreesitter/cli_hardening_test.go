package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type brokenPipeWriter struct{}

func (brokenPipeWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestGrepFlagValidationAndStdoutWriteError(t *testing.T) {
	srcFile := writeFile(t, "sample.go", "package p\nfunc f() {}\n")

	if code, _, errOut := runCLI(t, "", "grep", "-w", "func $NAME()", srcFile); code != 2 || !strings.Contains(errOut, "-w requires -r") {
		t.Fatalf("grep -w without -r = %d, err=%q, want exit 2", code, errOut)
	}
	if code, _, errOut := runCLI(t, "", "grep", "-r", "func g()", "-json", "func $NAME()", srcFile); code != 2 || !strings.Contains(errOut, "cannot be combined with -json") {
		t.Fatalf("grep -r -json = %d, err=%q, want exit 2", code, errOut)
	}

	var errBuf strings.Builder
	c := &cli{stdin: strings.NewReader(""), stdout: brokenPipeWriter{}, stderr: &errBuf}
	if code := c.grep([]string{"-r", "package q", "package p", srcFile}); code != 2 || !strings.Contains(errBuf.String(), "broken pipe") {
		t.Fatalf("grep -r stdout error = %d, err=%q, want exit 2 with broken pipe", code, errBuf.String())
	}
}

func TestCorpusTestFailsOnFormatErrorsAndEmitsStringJSON(t *testing.T) {
	root := t.TempDir()
	corpusDir := filepath.Join(root, "json", "test", "corpus")
	if err := os.MkdirAll(corpusDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := "not a valid corpus header\n"
	if err := os.WriteFile(filepath.Join(corpusDir, "bad.txt"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(t.TempDir(), "report.json")
	code, _, _ := runCLI(t, "", "test", "-root", root, "-langs", "json", "-json", jsonPath)
	if code != 1 {
		t.Fatalf("gotreesitter test on format error exited %d, want 1", code)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var reports []struct {
		FormatErrors []string `json:"FormatErrors"`
	}
	if err := json.Unmarshal(raw, &reports); err != nil {
		t.Fatalf("unmarshal report JSON: %v (raw=%s)", err, string(raw))
	}
	if len(reports) != 1 || len(reports[0].FormatErrors) == 0 || !strings.Contains(reports[0].FormatErrors[0], "expected header marker") {
		t.Fatalf("FormatErrors = %+v, want non-empty string error", reports)
	}

	if code, _, errOut := runCLI(t, "", "test", "-root", root, "-langs", "json", "extra"); code != 2 || !strings.Contains(errOut, "no positional arguments") {
		t.Fatalf("gotreesitter test extra arg = %d, err=%q, want exit 2", code, errOut)
	}
}
