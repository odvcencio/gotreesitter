//go:build js && wasm

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestGeneratedParseRejectsStoppedTree proves the generated-parser parse
// boundary reports a parser safety stop (injected iteration limit) as an
// error with the exact stop reason instead of publishing the partial tree,
// while valid source and ordinary syntax errors still return a result.
func TestGeneratedParseRejectsStoppedTree(t *testing.T) {
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	lang := entry.Language()
	source := []byte("package p\nvar x = 1\n")

	stoppedParser := gotreesitter.NewParser(lang)
	stoppedParser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 1})
	sexp, hasError, err := generatedParseResult(lang, source, stoppedParser)
	var stoppedErr *gotreesitter.ParseStoppedEarlyError
	if !errors.As(err, &stoppedErr) {
		t.Fatalf("stopped generated parse: sexp=%q hasError=%v err=%v, want iteration_limit stop", sexp, hasError, err)
	}
	if stoppedErr.Reason != gotreesitter.ParseStopIterationLimit {
		t.Fatalf("stopped generated parse reason = %q, want %q", stoppedErr.Reason, gotreesitter.ParseStopIterationLimit)
	}
	if sexp != "" || hasError {
		t.Fatalf("stopped generated parse published sexp=%q hasError=%v, want empty", sexp, hasError)
	}

	sexp, hasError, err = generatedParseResult(lang, source, nil)
	if err != nil {
		t.Fatalf("valid generated parse: %v", err)
	}
	if hasError || !strings.Contains(sexp, "source_file") {
		t.Fatalf("valid generated parse = %q hasError=%v, want a clean source_file", sexp, hasError)
	}

	sexp, hasError, err = generatedParseResult(lang, []byte("package p\nvar x = \n"), nil)
	if err != nil {
		t.Fatalf("syntax-error generated parse: %v", err)
	}
	if !hasError || sexp == "" {
		t.Fatalf("syntax-error generated parse = %q hasError=%v, want a completed tree reporting an error", sexp, hasError)
	}
}

// TestGeneratedParseAcceptsYAMLAcceptedPrefix proves a completed C-parity
// parse whose root ends before EOF (accepted_prefix) is returned as a
// completed error tree, not rejected as a safety stop.
func TestGeneratedParseAcceptsYAMLAcceptedPrefix(t *testing.T) {
	entry := grammars.DetectLanguageByName("yaml")
	if entry == nil {
		t.Skip("YAML is not included in this grammar subset")
	}
	sexp, hasError, err := generatedParseResult(entry.Language(), []byte("name: [\n"), nil)
	if err != nil {
		t.Fatalf("accepted_prefix generated parse: %v", err)
	}
	if !hasError || sexp == "" {
		t.Fatalf("accepted_prefix generated parse = %q hasError=%v, want a completed error tree", sexp, hasError)
	}
}
