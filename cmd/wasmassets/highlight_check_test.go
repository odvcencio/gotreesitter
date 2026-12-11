package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

func TestGenerateWithoutHighlightQueryWritesNothing_Scenario(t *testing.T) {
	name := ""
	for _, e := range grammars.AllLanguages() {
		if strings.TrimSpace(e.HighlightQuery) != "" {
			continue
		}
		if detected := grammars.DetectLanguageByName(e.Name); detected != nil && strings.TrimSpace(detected.HighlightQuery) == "" {
			name = e.Name
			break
		}
	}
	if name == "" {
		t.Skip("no registered language without a highlight query")
	}
	out := filepath.Join(t.TempDir(), "out")
	err := generate(name, out, "go", "go", "tinygo")
	if err == nil || !strings.Contains(err.Error(), "has no highlight query") {
		t.Fatalf("generate(%q) err = %v, want a highlight-query error", name, err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("output dir exists after failed check (stat err = %v), want nothing written", statErr)
	}
}

func TestValidateHighlightQuery_Scenario(t *testing.T) {
	if err := validateHighlightQuery("x", "  "); err == nil || !strings.Contains(err.Error(), "has no highlight query") {
		t.Fatalf("validateHighlightQuery(empty) = %v, want highlight-query error", err)
	}
	if err := validateHighlightQuery("x", "(identifier) @variable"); err != nil {
		t.Fatalf("validateHighlightQuery(non-empty) = %v, want nil", err)
	}
}
