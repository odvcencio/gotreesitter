package main

import (
	"flag"
	"io"
	"os"
	"sort"
	"strings"
	"testing"
)

// This profile uses the grammar updater's list in
// grammars/update_tier1_top50.txt. That updater list differs from the
// top-50 list defined in docs/v1-design.md (which does not define this
// profile), so do not sync this list from the design document.
func TestTop50ConfidenceLanguagesMatchesUpdateTier1File(t *testing.T) {
	const path = "../../grammars/update_tier1_top50.txt"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	want := make(map[string]struct{})
	var fileNames []string
	for _, line := range strings.Split(string(b), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		if _, dup := want[name]; dup {
			t.Errorf("%s contains duplicate name %q", path, name)
		}
		want[name] = struct{}{}
		fileNames = append(fileNames, name)
	}
	if len(fileNames) != 50 {
		t.Fatalf("%s has %d names, want exactly 50: %v", path, len(fileNames), fileNames)
	}
	if len(top50ConfidenceLanguages) != 50 {
		t.Errorf("top50ConfidenceLanguages has %d names, want exactly 50: %v", len(top50ConfidenceLanguages), top50ConfidenceLanguages)
	}

	got := make(map[string]struct{}, len(top50ConfidenceLanguages))
	for _, name := range top50ConfidenceLanguages {
		if _, dup := got[name]; dup {
			t.Errorf("top50ConfidenceLanguages contains duplicate name %q: %v", name, top50ConfidenceLanguages)
		}
		got[name] = struct{}{}
	}

	var missingFromConfidence, missingFromFile []string
	for name := range want {
		if _, ok := got[name]; !ok {
			missingFromConfidence = append(missingFromConfidence, name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			missingFromFile = append(missingFromFile, name)
		}
	}
	sort.Strings(missingFromConfidence)
	sort.Strings(missingFromFile)
	if len(missingFromConfidence) > 0 || len(missingFromFile) > 0 {
		t.Errorf("top50ConfidenceLanguages set differs from %s: in %s but missing from top50ConfidenceLanguages: %v; in top50ConfidenceLanguages but missing from %s: %v", path, path, missingFromConfidence, path, missingFromFile)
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

func TestCore90ConfidenceLanguagesNoDuplicates(t *testing.T) {
	combined := make([]string, 0, len(top50ConfidenceLanguages)+len(core90ExtraConfidenceLanguages))
	combined = append(combined, top50ConfidenceLanguages...)
	combined = append(combined, core90ExtraConfidenceLanguages...)

	seen := make(map[string]struct{}, len(combined))
	for _, name := range combined {
		if _, dup := seen[name]; dup {
			t.Errorf("core90 confidence languages contain duplicate name %q (combined length %d, top50 length %d, core90Extra length %d): %v", name, len(combined), len(top50ConfidenceLanguages), len(core90ExtraConfidenceLanguages), combined)
		}
		seen[name] = struct{}{}
	}
	t.Logf("core90 confidence list length: %d (top50ConfidenceLanguages=%d, core90ExtraConfidenceLanguages=%d)", len(combined), len(top50ConfidenceLanguages), len(core90ExtraConfidenceLanguages))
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
