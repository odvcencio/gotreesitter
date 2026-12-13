package main

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// Every top-level alternative of exhaustive_pattern and ccore_pattern in
// ci.yml must match at least one tracked file, so a path filter cannot
// silently lose a trigger by naming files that no longer exist. Matching
// uses regexp.MatchString (unanchored), so an alternative such as
// `cursor\.go` matches internal/engine/cursor.go; an alternative that names
// no tracked path at all, such as the removed parser_result_.*.go, fails.
func TestPathPatternAlternativesMatchTrackedFiles(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	files := scopeTrackedFiles(t)
	for _, name := range []string{"exhaustive_pattern", "ccore_pattern"} {
		re := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(name) + `='([^']+)'$`)
		m := re.FindStringSubmatch(string(data))
		if m == nil {
			t.Fatalf("ci.yml has no %s assignment", name)
		}
		alts := splitScopePatternAlternatives(m[1])
		if len(alts) == 0 {
			t.Fatalf("%s splits into no alternatives: %q", name, m[1])
		}
		for _, alt := range alts {
			altRe, err := regexp.Compile(alt)
			if err != nil {
				t.Fatalf("%s alternative %q: %v", name, alt, err)
			}
			found := false
			for _, file := range files {
				if altRe.MatchString(file) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s alternative %q matches no tracked file", name, alt)
			}
		}
	}
}

// splitScopePatternAlternatives splits a ^(...)$ path pattern into its
// top-level alternatives, ignoring "|" inside nested groups, character
// classes, and escapes.
func splitScopePatternAlternatives(pattern string) []string {
	inner := strings.TrimPrefix(pattern, "^(")
	inner = strings.TrimSuffix(inner, ")$")
	var parts []string
	depth := 0
	inClass := false
	escaped := false
	start := 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '(':
			if !inClass {
				depth++
			}
		case ')':
			if !inClass {
				depth--
			}
		case '|':
			if !inClass && depth == 0 {
				parts = append(parts, inner[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, inner[start:])
}

func scopeTrackedFiles(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = "../.."
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v\n%s", err, stderr.String())
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	if len(files) == 0 {
		t.Fatal("git ls-files returned no files")
	}
	return files
}
