package corpuscheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFileTrailingNonMarkerRecordsCaseError(t *testing.T) {
	data := []byte("stray text without marker\n")
	cases, err := ParseFile(data)
	if err != nil {
		t.Fatalf("ParseFile returned err=%v, want nil with per-case ParseError", err)
	}
	if len(cases) != 1 || cases[0].ParseError == nil {
		t.Fatalf("got %+v, want 1 case with ParseError", cases)
	}
}

func TestParseExpectedUnexpectedEOFAndEscapedQuote(t *testing.T) {
	for _, s := range []string{
		`(ERROR (UNEXPECTED EOF))`,
		`(ERROR (UNEXPECTED '\''))`,
	} {
		if _, err := ParseExpected(s); err != nil {
			t.Fatalf("ParseExpected(%q) failed: %v", s, err)
		}
	}
}

func TestRunLanguageWithOptionsMaxCasesWithinSingleFile(t *testing.T) {
	dir := t.TempDir()
	corpus := `===
one
===
{}
---
(document (object))

===
two
===
[]
---
(document (array))

===
three
===
1
---
(document (number))
`
	if err := os.WriteFile(filepath.Join(dir, "basic.txt"), []byte(corpus), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte(corpus), 0o644); err != nil {
		t.Fatal(err)
	}
	report := RunLanguageWithOptions("json", dir, RunOptions{MaxCases: 2})
	if report.Cases != 2 {
		t.Fatalf("report.Cases = %d, want 2", report.Cases)
	}
	if report.Files != 1 {
		t.Fatalf("report.Files = %d, want 1", report.Files)
	}
}

func TestRunLanguageEmptyDirSkipReason(t *testing.T) {
	report := RunLanguageWithOptions("json", t.TempDir(), RunOptions{})
	if !strings.Contains(report.SkipReason, "no corpus files found") {
		t.Fatalf("SkipReason = %q, want %q", report.SkipReason, "no corpus files found")
	}
}
