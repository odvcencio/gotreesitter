package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestSnippetValidUTF8OnMultibyteInput(t *testing.T) {
	shortASCII := strings.Repeat("a", 80)
	if got := snippet(shortASCII); got != shortASCII {
		t.Fatalf("snippet(80 ASCII) = %q, want unchanged", got)
	}

	longASCII := strings.Repeat("a", 85)
	if got := snippet(longASCII); got != strings.Repeat("a", 80)+"..." {
		t.Fatalf("snippet(85 ASCII) = %q, want 80 'a' + ...", got)
	}

	// Straddle byte 80 with 3-byte runes ("世").
	multibyte := strings.Repeat("a", 79) + "世界"
	got := snippet(multibyte)
	if !utf8.ValidString(got) {
		t.Fatalf("snippet produced invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("snippet(%q) = %q, want ... suffix", multibyte, got)
	}
	prefix := strings.TrimSuffix(got, "...")
	if len(prefix) > 80 {
		t.Fatalf("snippet prefix byte length = %d, want <= 80", len(prefix))
	}
}

func TestEmitJSONWriteErrorReturnsNonZero(t *testing.T) {
	var errOut bytes.Buffer
	c := &cli{stdout: failingWriter{}, stderr: &errOut}
	code := c.emitJSON(map[string]string{"ok": "yes"})
	if code == 0 {
		t.Fatalf("emitJSON on failing writer returned 0, want non-zero")
	}
	if !strings.Contains(errOut.String(), "broken pipe") {
		t.Fatalf("stderr = %q, want broken pipe error", errOut.String())
	}
}

func TestGrepWriteAtomicPreservesModeAndContent(t *testing.T) {
	path := writeFile(t, "mode.go", goSrc)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "", "grep", "-w", "-r", "sum($A, $B)", "add($A, $B)", path)
	if code != 0 || errOut != "" {
		t.Fatalf("grep -w = %d, out=%q, err=%q", code, out, errOut)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Fatalf("file mode after grep -w = %04o, want 0640", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sum(1, 2)") {
		t.Fatalf("rewritten file = %q, want sum(1, 2)", string(data))
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".gotreesitter-grep-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("leftover temp files = %v", matches)
	}
}
