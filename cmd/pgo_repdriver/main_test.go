package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunProfileRejectsNonPositiveIterations(t *testing.T) {
	for _, iterations := range []int{0, -1, -400} {
		err := runProfile(t.TempDir(), filepath.Join(t.TempDir(), "cpu.pgo"), iterations)
		if err == nil {
			t.Fatalf("runProfile(iterations=%d): got nil error, want rejection", iterations)
		}
		if !strings.Contains(err.Error(), "iterations must be positive") {
			t.Fatalf("runProfile(iterations=%d): got error %q, want %q", iterations, err, "iterations must be positive")
		}
	}
}
