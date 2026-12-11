package main

import (
	"os"
	"strings"
	"testing"
)

func TestGrepWriteReadOnlyFileReportsErrorAndContinues_Scenario(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only files are writable by root")
	}
	ro := writeFile(t, "a.go", goSrc)
	if err := os.Chmod(ro, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o644) })
	rw := writeFile(t, "b.go", goSrc)

	code, out, errOut := runCLI(t, "", "grep", "-w", "-r", "sum($A, $B)", "add($A, $B)", ro, rw)
	if code != 1 {
		t.Fatalf("grep -w = %d, want 1; stdout %q stderr %q", code, out, errOut)
	}
	want := "gotreesitter grep: write " + ro + ":"
	if !strings.Contains(errOut, want) {
		t.Fatalf("stderr = %q, want it to contain %q", errOut, want)
	}
	data, err := os.ReadFile(rw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sum(1, 2)") {
		t.Fatalf("second file = %q, want it rewritten after the first write failed", data)
	}
}
