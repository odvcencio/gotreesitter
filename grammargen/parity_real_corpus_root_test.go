package grammargen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestRemapParityCorpusPath(t *testing.T) {
	cases := []struct{ path, root, want string }{
		{"/tmp/grammar_parity/json/src/grammar.json", "", "/tmp/grammar_parity/json/src/grammar.json"},
		{"/tmp/grammar_parity/json/src/grammar.json", "/tmp/grammar_parity", "/tmp/grammar_parity/json/src/grammar.json"},
		{"/tmp/grammar_parity/json/src/grammar.json", "/durable/corpora", "/durable/corpora/json/src/grammar.json"},
		{"/tmp/grammar_parity/php/php/src/grammar.json", "/durable/corpora", "/durable/corpora/php/php/src/grammar.json"},
		{"/elsewhere/grammar.json", "/durable/corpora", "/elsewhere/grammar.json"},
		{"", "/durable/corpora", ""},
	}
	for _, c := range cases {
		if got := remapParityCorpusPath(c.path, c.root); got != c.want {
			t.Errorf("remapParityCorpusPath(%q, %q) = %q, want %q", c.path, c.root, got, c.want)
		}
	}
}

func TestParityGrammarRepoRootCustomRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "json", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := importParityGrammar{
		name:     "json",
		jsonPath: "/tmp/grammar_parity/json/src/grammar.json",
	}
	got := parityGrammarRepoRoot(g, root)
	want := filepath.Join(root, "json")
	if got != want {
		t.Errorf("parityGrammarRepoRoot custom root = %q, want %q", got, want)
	}
}

func TestCommittedRealCorpusFloorsRespectEligibleCap(t *testing.T) {
	floors, found, err := loadRealCorpusFloorFile(defaultRealCorpusFloorsPath())
	if err != nil {
		t.Fatalf("load committed real-corpus floors: %v", err)
	}
	if !found {
		t.Fatal("committed real-corpus floors are missing")
	}
	if floors.MaxCases <= 0 {
		t.Fatalf("committed max_cases = %d, want a positive cap", floors.MaxCases)
	}
	if got := defaultMaxCasesForProfile(realCorpusProfileAggressive); got != floors.MaxCases {
		t.Fatalf("aggressive default max cases = %d, committed floor uses %d", got, floors.MaxCases)
	}
}

func TestLoadRealCorpusFloorsRejectsEligibleAboveCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "floors.json")
	data := []byte(`{
  "version": 3,
  "max_cases": 2,
  "metrics": {
    "example": {"eligible": 3, "no_error": 1, "sexpr_parity": 1, "deep_parity": 1}
  }
}`)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write invalid floor fixture: %v", err)
	}
	if _, _, err := loadRealCorpusFloorFile(path); err == nil {
		t.Fatal("loadRealCorpusFloorFile accepted eligible count above max_cases")
	}
}

// TestRealCorpusRequiredCoverage covers A8-10: an enabled run must fail
// rather than pass when it compared nothing, requested an unknown or
// contradictory selection, or missed a required grammar.
func TestRealCorpusRequiredCoverage(t *testing.T) {
	known := knownParityGrammarNames()
	if len(known) == 0 {
		t.Fatal("importParityGrammars is empty")
	}
	var names []string
	for name := range known {
		names = append(names, name)
	}
	if len(names) < 2 {
		t.Fatal("need at least two grammars")
	}
	first, second := names[0], names[1]
	if _, _, err := parseRealCorpusSelection("definitely_not_a_grammar_xyz", "", known); err == nil {
		t.Error("unknown ONLY grammar accepted")
	}
	if _, _, err := parseRealCorpusSelection(first, first, known); err == nil {
		t.Error("grammar in both ONLY and SKIP accepted")
	}
	if _, _, err := parseRealCorpusSelection("", "definitely_not_a_grammar_xyz", known); err == nil {
		t.Error("unknown SKIP grammar accepted")
	}
	only, skip, err := parseRealCorpusSelection(first+","+second, "", known)
	if err != nil {
		t.Fatalf("valid ONLY rejected: %v", err)
	}
	if len(only) != 2 || len(skip) != 0 {
		t.Fatalf("selection = only %v skip %v", only, skip)
	}
	if _, _, err := parseRealCorpusSelection("", "", known); err != nil {
		t.Fatalf("empty selection rejected: %v", err)
	}
	if err := validateRealCorpusRoot(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Error("absent corpus root accepted")
	}
	fileRoot := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateRealCorpusRoot(fileRoot); err == nil {
		t.Error("file corpus root accepted")
	}
	if err := validateRealCorpusRoot(t.TempDir()); err != nil {
		t.Errorf("valid corpus root rejected: %v", err)
	}
	cases := []struct {
		name      string
		selected  []string
		completed []string
		explicit  bool
		wantErr   bool
	}{
		{"no selected", nil, nil, false, true},
		{"no candidates discovered", []string{first}, nil, false, true},
		{"all erroneous reference parses", []string{first}, nil, true, true},
		{"valid required sample", []string{first}, []string{first}, true, false},
		{"two requested one available explicit", []string{first, second}, []string{first}, true, true},
		{"two requested one available partial nonexplicit", []string{first, second}, []string{first}, false, false},
		{"both requested completed", []string{first, second}, []string{first, second}, true, false},
	}
	for _, tc := range cases {
		err := validateRealCorpusCoverage(tc.selected, tc.completed, tc.explicit)
		if tc.wantErr && err == nil {
			t.Errorf("%s: coverage accepted, want error", tc.name)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: coverage rejected: %v", tc.name, err)
		}
	}
	limits := []struct {
		key string
		val string
	}{
		{realCorpusMaxCasesEnv, "0"},
		{realCorpusMaxCasesEnv, "-3"},
		{realCorpusMaxCasesEnv, "abc"},
		{realCorpusMaxGrammarsEnv, "-1"},
		{realCorpusMaxGrammarsEnv, "xyz"},
	}
	for _, lim := range limits {
		t.Setenv(lim.key, lim.val)
		if _, err := getenvIntStrict(lim.key, 7, lim.key == realCorpusMaxGrammarsEnv); err == nil {
			t.Errorf("limit %s=%q accepted", lim.key, lim.val)
		}
	}
	t.Setenv(realCorpusMaxCasesEnv, "12")
	if n, err := getenvIntStrict(realCorpusMaxCasesEnv, 7, false); err != nil || n != 12 {
		t.Errorf("valid limit = %d, %v, want 12, nil", n, err)
	}
	t.Setenv(realCorpusMaxGrammarsEnv, "0")
	if n, err := getenvIntStrict(realCorpusMaxGrammarsEnv, 7, true); err != nil || n != 0 {
		t.Errorf("zero max-grammars = %d, %v, want 0, nil", n, err)
	}
}

func knownParityGrammarNames() map[string]bool {
	names := make(map[string]bool, len(importParityGrammars))
	for _, g := range importParityGrammars {
		names[g.name] = true
	}
	return names
}
func parseRealCorpusSelection(onlyRaw, skipRaw string, known map[string]bool) (map[string]bool, map[string]bool, error) {
	parse := func(raw string) (map[string]bool, error) {
		out := map[string]bool{}
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if known != nil && !known[part] {
				return nil, fmt.Errorf("unknown grammar %q in real-corpus selection", part)
			}
			out[part] = true
		}
		return out, nil
	}
	only, err := parse(onlyRaw)
	if err != nil {
		return nil, nil, err
	}
	skip, err := parse(skipRaw)
	if err != nil {
		return nil, nil, err
	}
	for name := range only {
		if skip[name] {
			return nil, nil, fmt.Errorf("grammar %q selected by both ONLY and SKIP", name)
		}
	}
	return only, skip, nil
}
func validateRealCorpusRoot(root string) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("real corpus root is empty")
	}
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("real corpus root unavailable: %s (%w)", root, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("real corpus root is not a directory: %s", root)
	}
	return nil
}
func validateRealCorpusCoverage(selected, completed []string, explicit bool) error {
	if len(selected) == 0 {
		return fmt.Errorf("real corpus: no grammars selected")
	}
	if len(completed) == 0 {
		return fmt.Errorf("real corpus: no grammars positively compared (selected %d, completed 0)", len(selected))
	}
	if explicit {
		done := make(map[string]bool, len(completed))
		for _, n := range completed {
			done[n] = true
		}
		var missing []string
		for _, n := range selected {
			if !done[n] {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			return fmt.Errorf("real corpus: requested grammars without positive comparisons: %s", strings.Join(missing, ","))
		}
	}
	return nil
}
func getenvIntStrict(key string, def int, allowZero bool) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s=%q: %w", key, raw, err)
	}
	if n < 0 || (n == 0 && !allowZero) {
		return 0, fmt.Errorf("invalid %s=%d", key, n)
	}
	return n, nil
}
