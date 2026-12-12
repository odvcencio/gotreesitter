package walk

import (
	"errors"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestWalkRejectsStoppedTree checks that a parser safety stop (here a
// deterministic iteration limit) is reported as an error with the exact stop
// reason instead of being published as an ordinary completed parse, while
// valid source and ordinary syntax errors keep their existing behaviour.
func TestWalkRejectsStoppedTree(t *testing.T) {
	lang := grammars.GoLanguage()
	valid := []byte("package p\nvar x = 1\n")

	// Stopped parse: no root/walker may be published as ordinary output.
	limited := gts.NewParser(lang)
	limited.SetParseWorkLimits(gts.ParseWorkLimits{IterationLimit: 1})
	root, w, err := parseWithParser(limited, lang, valid)
	if err == nil {
		t.Fatal("stopped parse: got nil error, want ParseStoppedEarlyError")
	}
	var stopped *gts.ParseStoppedEarlyError
	if !errors.As(err, &stopped) {
		t.Fatalf("stopped parse: error = %v, want ParseStoppedEarlyError", err)
	}
	if stopped.Reason != gts.ParseStopIterationLimit {
		t.Fatalf("stopped parse: reason = %q, want %q", stopped.Reason, gts.ParseStopIterationLimit)
	}
	if !errors.Is(err, gts.ErrParseStoppedEarly) {
		t.Fatalf("stopped parse: error %v does not match ErrParseStoppedEarly", err)
	}
	if root != nil || w != nil {
		t.Fatalf("stopped parse: got root=%v walker=%v, want both nil", root, w)
	}

	// Valid source through the public entry point still parses cleanly.
	root, w, err = ParseWithLanguage(lang, valid)
	if err != nil {
		t.Fatalf("valid source: unexpected error: %v", err)
	}
	if root == nil || w == nil {
		t.Fatalf("valid source: got root=%v walker=%v, want both non-nil", root, w)
	}
	if root.HasError() {
		t.Fatalf("valid source: root has error, want clean tree")
	}

	// Ordinary syntax error on a completed parse is preserved: root and
	// walker are returned with a (non-stopped) syntax error.
	root, w, err = ParseWithLanguage(lang, []byte("package p\nvar x = \n"))
	if err == nil {
		t.Fatal("syntax error source: got nil error, want syntax error")
	}
	var stopped2 *gts.ParseStoppedEarlyError
	if errors.As(err, &stopped2) {
		t.Fatalf("syntax error source: error = %v, must not be a stopped-early error", err)
	}
	if root == nil || w == nil {
		t.Fatalf("syntax error source: got root=%v walker=%v, want both non-nil", root, w)
	}
}
