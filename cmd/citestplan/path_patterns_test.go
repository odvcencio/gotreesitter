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
// silently lose a trigger by naming files that no longer exist. CI applies
// each pattern to a whole path, anchored (grep -Eq "^(...)$"), so each
// alternative is compiled anchored as "^(?:alt)$": an alternative such as
// `parser_result_.*\.go` does not match internal/engine/parser_result_x.go,
// even though an unanchored match would find it there.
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
			live, err := patternAlternativeLive(alt, files)
			if err != nil {
				t.Fatalf("%s alternative %q: %v", name, alt, err)
			}
			if !live {
				t.Errorf("%s alternative %q matches no tracked file", name, alt)
			}
		}
	}
}

// patternAlternativeLive reports whether alt, compiled anchored as
// "^(?:alt)$" exactly as CI's grep -Eq "^(...)$" applies a pattern to a
// whole path, matches at least one file in files.
func patternAlternativeLive(alt string, files []string) (bool, error) {
	re, err := regexp.Compile("^(?:" + alt + ")$")
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if re.MatchString(file) {
			return true, nil
		}
	}
	return false, nil
}

func TestPatternAlternativeLiveAnchored(t *testing.T) {
	live, err := patternAlternativeLive(`parser_result_.*\.go`, []string{"internal/engine/parser_result_x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if live {
		t.Errorf("parser_result_.*\\.go is live for internal/engine/parser_result_x.go under anchored matching; want dead")
	}
	live, err = patternAlternativeLive(`parser_result_.*\.go`, []string{"parser_result_x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !live {
		t.Errorf("parser_result_.*\\.go is dead for parser_result_x.go; want live")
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
