package main

import (
	"flag"
	"io"
	"strings"
	"testing"
)

func TestTop50ConfidenceLanguages(t *testing.T) {
	if len(top50ConfidenceLanguages) != 50 {
		t.Fatalf("top50ConfidenceLanguages has %d names, want exactly 50: %v", len(top50ConfidenceLanguages), top50ConfidenceLanguages)
	}

	seen := make(map[string]struct{}, len(top50ConfidenceLanguages))
	for _, name := range top50ConfidenceLanguages {
		if _, dup := seen[name]; dup {
			t.Fatalf("top50ConfidenceLanguages contains duplicate name %q: %v", name, top50ConfidenceLanguages)
		}
		seen[name] = struct{}{}
	}

	for _, want := range []string{"dockerfile", "proto", "groovy", "vue", "solidity", "matlab"} {
		if _, ok := seen[want]; !ok {
			t.Errorf("top50ConfidenceLanguages missing %q: %v", want, top50ConfidenceLanguages)
		}
	}
	for _, unwanted := range []string{"json5", "gomod", "ini", "d", "awk", "elm"} {
		if _, ok := seen[unwanted]; ok {
			t.Errorf("top50ConfidenceLanguages must not contain %q: %v", unwanted, top50ConfidenceLanguages)
		}
	}
}

func TestCore90ExtraConfidenceLanguagesDisjointFromTop50(t *testing.T) {
	top50 := make(map[string]struct{}, len(top50ConfidenceLanguages))
	for _, name := range top50ConfidenceLanguages {
		top50[name] = struct{}{}
	}
	for _, name := range core90ExtraConfidenceLanguages {
		if _, ok := top50[name]; ok {
			t.Errorf("language %q is in both top50ConfidenceLanguages and core90ExtraConfidenceLanguages", name)
		}
	}
}

func TestRootTestsFlagDefaultsToFalse(t *testing.T) {
	newFlagSet := func() (*flag.FlagSet, *bool) {
		fs := flag.NewFlagSet("harnessgate-test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var runRootTests bool
		registerRootTestsFlag(fs, &runRootTests)
		return fs, &runRootTests
	}

	fs, runRootTests := newFlagSet()
	if err := fs.Parse(nil); err != nil {
		t.Fatalf("parse with no args: %v", err)
	}
	if *runRootTests {
		t.Fatal("-root-tests defaults to true, want false (root tests must be off by default)")
	}

	f := fs.Lookup("root-tests")
	if f == nil {
		t.Fatal("flag -root-tests is not registered")
	}
	if f.DefValue != "false" {
		t.Fatalf("-root-tests default is %q, want \"false\"", f.DefValue)
	}
	if !strings.Contains(f.Usage, "off by default") {
		t.Fatalf("-root-tests help %q does not say it is off by default", f.Usage)
	}
	if !strings.Contains(f.Usage, "container") {
		t.Fatalf("-root-tests help %q does not say root tests must be opted into inside a container", f.Usage)
	}

	// Opting in explicitly must still work.
	fsOptIn, runRootTestsOptIn := newFlagSet()
	if err := fsOptIn.Parse([]string{"-root-tests"}); err != nil {
		t.Fatalf("parse with -root-tests: %v", err)
	}
	if !*runRootTestsOptIn {
		t.Fatal("-root-tests explicitly set did not enable root tests")
	}
}
