//go:build cgo && treesitter_c_parity

package main

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// A language whose samples never reach the mode loop (setup failure, or
// parity failure without --time-parity-failures) must not be reported by
// the edit tracker as having no applicable edit target. Other rules
// (parity coverage, parity failures) report those causes accurately.
func TestEditModeTrackerSkipsLanguageThatNeverReachesModeLoop(t *testing.T) {
	tracker := newEditModeTracker([]string{"go", "python"}, []string{"go_full", "go_edit"})
	// No sample for any language reaches runModesForSample here; in
	// particular every python sample skipped the mode loop.
	if err := tracker.validate(); err != nil {
		t.Fatalf("validate() = %v, want nil for languages that never reached the mode loop", err)
	}
}

func TestValidateResolvedEditRejectsZeroInputEdit(t *testing.T) {
	lang := grammars.GoLanguage()
	r := &runner{
		name:     "go",
		goLang:   lang,
		goParser: gotreesitter.NewParser(lang),
		support:  grammars.ParseSupport{Name: "go", Backend: grammars.ParseBackendDFA},
	}
	source := []byte("package p\nfunc add(a int, b int) int { return a + b }\n")
	edits := []editSpec{{Language: "go", Name: "function_body_single_byte", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	resolved, err := resolveEdit(r, source, edits)
	if err != nil {
		t.Fatalf("resolveEdit: %v", err)
	}
	if resolved.InputEdit == (gotreesitter.InputEdit{}) {
		t.Fatalf("precondition: resolveEdit stored a zero InputEdit, want non-zero")
	}
	// The valid resolved edit validates and executes.
	if err := validateResolvedEdit(r, source, resolved); err != nil {
		t.Fatalf("precondition: validateResolvedEdit(valid) = %v, want nil", err)
	}

	zero := resolved
	zero.InputEdit = gotreesitter.InputEdit{}
	if err := validateResolvedEdit(r, source, zero); err == nil {
		t.Fatalf("validateResolvedEdit with zero InputEdit = nil, want error")
	} else if !strings.Contains(err.Error(), "zero") {
		t.Fatalf("validateResolvedEdit with zero InputEdit err = %v, want it to mention zero", err)
	}

	// Execution must also reject a zero edit rather than applying it.
	prep, err := prepareEditIteration(r, source)
	if err != nil {
		t.Fatalf("prepareEditIteration: %v", err)
	}
	if _, err := executeEditIteration(r, prep, source, &zero, false); err == nil {
		t.Fatalf("executeEditIteration with zero InputEdit = nil, want error")
	} else if !strings.Contains(err.Error(), "zero") {
		t.Fatalf("executeEditIteration with zero InputEdit err = %v, want it to mention zero", err)
	}

	// A stored edit that differs from the recomputed candidate edit is
	// also rejected by validation, so validation and execution cannot
	// silently use different edits.
	mismatched := resolved
	mismatched.InputEdit.StartByte++
	if err := validateResolvedEdit(r, source, mismatched); err == nil {
		t.Fatalf("validateResolvedEdit with mismatched InputEdit = nil, want error")
	}
}
