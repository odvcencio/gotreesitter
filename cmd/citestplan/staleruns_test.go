package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestExpandPatternExactLiteral(t *testing.T) {
	alts, err := expandPattern(`^TestFoo$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 1 || alts[0].kind != altExact || alts[0].text != "TestFoo" {
		t.Fatalf("alts = %+v", alts)
	}
}

func TestExpandPatternAlternation(t *testing.T) {
	alts, err := expandPattern(`^(TestA|TestB)$`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]altKind{}
	for _, a := range alts {
		got[a.text] = a.kind
	}
	want := map[string]altKind{"TestA": altExact, "TestB": altExact}
	if len(got) != len(want) {
		t.Fatalf("alts = %+v", alts)
	}
	for name, kind := range want {
		if got[name] != kind {
			t.Fatalf("alt %q kind = %v, want %v", name, got[name], kind)
		}
	}
}

func TestExpandPatternMultiLineListWithPrefixFragment(t *testing.T) {
	// Mirrors ci.yml's phase0_tagged_suite shape: a mix of exact names and a
	// trailing ".*" prefix fragment joined into one anchored alternation.
	alts, err := expandPattern(`^(TestAdmissionCandidateBoundedRecursiveInsertionCorpus|TestCompactIncrementalExecution.*)$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 2 {
		t.Fatalf("alts = %+v", alts)
	}
	byText := map[string]altKind{}
	for _, a := range alts {
		byText[a.text] = a.kind
	}
	if byText["TestAdmissionCandidateBoundedRecursiveInsertionCorpus"] != altExact {
		t.Fatalf("exact alt missing/misclassified: %+v", alts)
	}
	if byText["TestCompactIncrementalExecution"] != altPrefix {
		t.Fatalf("prefix alt missing/misclassified: %+v", alts)
	}
}

func TestExpandPatternNestedGroupAndOptional(t *testing.T) {
	alts, err := expandPattern(`^TestPackage2Scala(Falsifier(PhysicalMergeMinimal|OwnedLexerComposition)|Incremental((EOFComposition)?CleanMissingTransitions))$`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"TestPackage2ScalaFalsifierPhysicalMergeMinimal":                    true,
		"TestPackage2ScalaFalsifierOwnedLexerComposition":                   true,
		"TestPackage2ScalaIncrementalCleanMissingTransitions":               true,
		"TestPackage2ScalaIncrementalEOFCompositionCleanMissingTransitions": true,
	}
	if len(alts) != len(want) {
		t.Fatalf("alts = %+v", alts)
	}
	for _, a := range alts {
		if a.kind != altExact {
			t.Fatalf("alt %+v should be exact", a)
		}
		if !want[a.text] {
			t.Fatalf("unexpected alternative %q", a.text)
		}
	}
}

func TestExpandPatternUnanchoredTailIsPrefix(t *testing.T) {
	// No trailing "$": go test's -run does a substring match, so this
	// matches anything starting with the literal, not just an exact name.
	alts, err := expandPattern(`^TestMergeEventCensus`)
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 1 || alts[0].kind != altPrefix || alts[0].text != "TestMergeEventCensus" {
		t.Fatalf("alts = %+v", alts)
	}
}

func TestExpandPatternUnanchoredHeadStaysExactWhenTailAnchored(t *testing.T) {
	// The subtest-path first segment form used for
	// "^Name$/${var}$": no leading "^" but the retained first segment still
	// ends in "$", so it should still require an exact identifier.
	alts, err := expandPattern(`TestAdmissionCandidateExactExternalPayloadCorpus$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 1 || alts[0].kind != altExact || alts[0].text != "TestAdmissionCandidateExactExternalPayloadCorpus" {
		t.Fatalf("alts = %+v", alts)
	}
}

func TestExpandPatternInvalidRegexpErrors(t *testing.T) {
	if _, err := expandPattern(`^Test(Unclosed`); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestFirstSegmentSplitsOnSubtestSlash(t *testing.T) {
	if got := firstSegment(`^TestFoo$/${grammar}$`); got != `^TestFoo$` {
		t.Fatalf("firstSegment = %q", got)
	}
	if got := firstSegment(`^TestFoo$`); got != `^TestFoo$` {
		t.Fatalf("firstSegment = %q", got)
	}
}

func TestSplitTopLevelAlternativesAndFirstLevels(t *testing.T) {
	cases := []struct {
		pattern         string
		wantAlts        []string
		wantFirstLevels []string
	}{
		{"A/B", []string{"A/B"}, []string{"A"}},
		{"A|B/C", []string{"A", "B/C"}, []string{"A", "B"}},
		{"(A/B|C)", []string{"(A/B|C)"}, []string{"(A/B|C)"}},
		{"[/]x/y", []string{"[/]x/y"}, []string{"[/]x"}},
		{`a\/b/c`, []string{`a\/b/c`}, []string{`a\/b`}},
	}
	equal := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	for _, tc := range cases {
		if got := topLevelAlternatives(tc.pattern); !equal(got, tc.wantAlts) {
			t.Errorf("topLevelAlternatives(%q) = %q, want %q", tc.pattern, got, tc.wantAlts)
		}
		if got := firstLevelAlternatives(tc.pattern); !equal(got, tc.wantFirstLevels) {
			t.Errorf("firstLevelAlternatives(%q) = %q, want %q", tc.pattern, got, tc.wantFirstLevels)
		}
		if len(tc.wantAlts) == 1 {
			if got := firstSegment(tc.pattern); got != tc.wantFirstLevels[0] {
				t.Errorf("firstSegment(%q) = %q, want %q", tc.pattern, got, tc.wantFirstLevels[0])
			}
		}
	}
}

func TestExtractScriptVarsSingleLine(t *testing.T) {
	script := `
set -euo pipefail
admission='^TestFoo(A|B)$'
GOMAXPROCS=1 go test . -run "$admission" -count=1
`
	sv := extractScriptVars(script)
	if sv.byName["admission"] != `^TestFoo(A|B)$` {
		t.Fatalf("byName[admission] = %q", sv.byName["admission"])
	}
	if len(sv.blocks) != 0 {
		t.Fatalf("blocks = %v", sv.blocks)
	}
}

func TestExtractScriptVarsMultiLineBlock(t *testing.T) {
	script := "set -euo pipefail\n" +
		"tests='\n" +
		"TestOne\n" +
		"TestTwo\n" +
		"TestThree.*\n" +
		"'\n" +
		"pattern=\"^($(printf '%s' \"$tests\" | tr -s '[:space:]' '\\n' | sed '/^$/d' | paste -sd'|'))\\$\"\n" +
		"go test . -run \"$pattern\" -count=1\n"
	sv := extractScriptVars(script)
	if len(sv.blocks) != 1 {
		t.Fatalf("blocks = %v", sv.blocks)
	}
	want := "^(TestOne|TestTwo|TestThree.*)$"
	if sv.blocks[0] != want {
		t.Fatalf("blocks[0] = %q, want %q", sv.blocks[0], want)
	}
	// "pattern" itself resolves via naive same-line quote matching to a
	// truncated, command-substitution-looking value; it must not be usable
	// directly, only through the sole-block fallback.
	if v, ok := sv.byName["pattern"]; ok && !looksDynamic(v) {
		t.Fatalf("byName[pattern] = %q should look dynamic", v)
	}
}

func TestExtractScriptVarsCaseArmList(t *testing.T) {
	script := "set -euo pipefail\n" +
		"for grammar in c yaml; do\n" +
		"  case \"$grammar\" in\n" +
		"    c) tests='TestAlpha TestBeta' ;;\n" +
		"    yaml) tests='TestGamma' ;;\n" +
		"  esac\n" +
		"pattern=\"^($(printf '%s' \"$tests\" | tr ' ' '|'))$\"\n" +
		"go test . -run \"$pattern\" -count=1\n" +
		"done\n"
	sv := extractScriptVars(script)
	if len(sv.blocks) != 1 {
		t.Fatalf("blocks = %v, want one combined case-arm block", sv.blocks)
	}
	want := "^(TestAlpha|TestBeta|TestGamma)$"
	if sv.blocks[0] != want {
		t.Fatalf("blocks[0] = %q, want %q", sv.blocks[0], want)
	}
	pattern, skip, reason := resolveContent("$pattern", sv)
	if skip {
		t.Fatalf("unexpected skip: %s", reason)
	}
	if pattern != want {
		t.Fatalf("pattern = %q, want %q", pattern, want)
	}
}

func TestResolveContentBareVariableFallsBackToSoleBlock(t *testing.T) {
	sv := scriptVars{
		byName: map[string]string{"pattern": "$(printf '%s' "},
		blocks: []string{"^(TestOne|TestTwo)$"},
	}
	pattern, skip, reason := resolveContent("$pattern", sv)
	if skip {
		t.Fatalf("unexpected skip: %s", reason)
	}
	if pattern != "^(TestOne|TestTwo)$" {
		t.Fatalf("pattern = %q", pattern)
	}
}

func TestResolveContentSkipsDynamicAndNoOpAndUnresolved(t *testing.T) {
	cases := []struct {
		raw string
		sv  scriptVars
	}{
		{"^$", scriptVars{byName: map[string]string{}}},
		{"^${{ matrix.target }}$", scriptVars{byName: map[string]string{}}},
		{"$unknownVar", scriptVars{byName: map[string]string{}}},
	}
	for _, tc := range cases {
		_, skip, reason := resolveContent(tc.raw, tc.sv)
		if !skip {
			t.Fatalf("raw %q: expected skip", tc.raw)
		}
		if reason == "" {
			t.Fatalf("raw %q: expected a reason", tc.raw)
		}
	}
}

func TestFindRunPatternsIgnoresBacktickDocLines(t *testing.T) {
	script := "set -euo pipefail\n" +
		"go test . -run '^TestReal$' -count=1\n" +
		"echo \"`go test . -run '^TestGhostOnlyInDocs$'` exited\"\n"
	cleaned := stripDocLines(script)
	got := findRunPatterns(cleaned)
	want := []string{"^TestReal$"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("findRunPatterns = %v, want %v (the backtick doc line must not surface TestGhostOnlyInDocs)", got, want)
	}
}

func TestCollectDefinedFuncNamesIgnoresBuildTags(t *testing.T) {
	dir := t.TempDir()
	src := "//go:build some_exotic_tag\n\npackage pkg\n\nimport \"testing\"\n\nfunc TestTagged(t *testing.T) {}\nfunc BenchmarkTagged(b *testing.B) {}\nfunc FuzzTagged(f *testing.F) {}\nfunc ExampleTagged() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "tagged_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	names, err := collectDefinedFuncNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TestTagged", "BenchmarkTagged", "FuzzTagged", "ExampleTagged"} {
		if !names[want] {
			t.Fatalf("names missing %q: %v", want, names)
		}
	}
}

func TestAuditWorkflowFileFindsStaleName(t *testing.T) {
	data := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          go test . -run '^(TestReal|TestGhost)$' -count=1
`)
	defined := map[string]bool{"TestReal": true}
	sortedNames := []string{"TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Fatalf("checked = %d", checked)
	}
	if len(findings) != 1 || findings[0].Name != "TestGhost" {
		t.Fatalf("findings = %+v", findings)
	}
	if !strings.Contains(findings[0].String(), "TestGhost") {
		t.Fatalf("finding string = %q", findings[0].String())
	}
}

func TestAuditWorkflowDynamicSubtestSegmentReportsGhost(t *testing.T) {
	data := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          pattern="^(TestReal|TestGhost)/${lang}$"
          go test . --run "$pattern" -count=1
`)
	defined := map[string]bool{"TestReal": true}
	sortedNames := []string{"TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Fatalf("checked = %d, want 1 (the first segment must be checked despite the dynamic subtest segment)", checked)
	}
	if len(findings) != 1 || findings[0].Name != "TestGhost" {
		t.Fatalf("findings = %+v, want TestGhost reported stale", findings)
	}
}

func TestExpandPatternOptionalSubtestPartDropsSlashAlternative(t *testing.T) {
	alts, err := expandPattern(`^TestReal(/.*)?$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 1 || alts[0].kind != altExact || alts[0].text != "TestReal" {
		t.Fatalf("alts = %+v, want only the exact top-level name TestReal (no TestReal/ prefix alternative)", alts)
	}
}

func TestAuditWorkflowShellVariableExpansionAlternativeIsDynamic(t *testing.T) {
	// In double quotes the shell expands $lang and $_suffix, so those
	// alternatives are dynamic and must be skipped; the real name passes
	// and the true stale name TestGhost is still reported.
	data := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          go test . -run "^TestReal$|^TestReal_$lang$|^TestReal_$_suffix$|^TestGhost$" -count=1
`)
	defined := map[string]bool{"TestReal": true}
	sortedNames := []string{"TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Fatalf("checked = %d, want 1 (findings = %+v)", checked, findings)
	}
	if len(findings) != 1 || findings[0].Name != "TestGhost" {
		t.Fatalf("findings = %+v, want only TestGhost reported stale (no TestReal_lang/TestReal__suffix dynamic findings)", findings)
	}
}

func TestAuditWorkflowOptionalSubtestPartChecksTopLevelName(t *testing.T) {
	cases := []struct {
		name   string
		script string
	}{
		{
			name:   "optional unbounded subtest part",
			script: `go test . -run '^TestReal(/.*)?$|^TestGhost(/.*)?$' -count=1`,
		},
		{
			name:   "optional literal subtest part",
			script: `go test . -run '^TestReal(/sub)?$|^TestGhost(/sub)?$' -count=1`,
		},
	}
	for _, tc := range cases {
		data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
		defined := map[string]bool{"TestReal": true}
		sortedNames := []string{"TestReal"}
		findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if checked != 1 {
			t.Fatalf("%s: checked = %d, want 1 (findings = %+v)", tc.name, checked, findings)
		}
		if len(findings) != 1 || findings[0].Name != "TestGhost" {
			t.Fatalf("%s: findings = %+v, want only TestGhost reported stale (TestReal must pass and no TestReal/ prefix finding)", tc.name, findings)
		}
	}
}

func TestAuditWorkflowTopLevelAlternativeReportsGhostAndDynamicSkips(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "ghost after top-level pipe with a subtest level",
			script:      "go test . -run '^TestReal/x$|^TestGhost$' -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "dynamic subtest segment in one alternative does not hide ghost in another",
			script:      "go test . -run '^TestReal/${lang}$|^TestGhost$' -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "dynamic subtest segment in one alternative via a shell variable does not hide ghost in another",
			script:      "pattern=\"^TestReal/${lang}$|^TestGhost$\"\ngo test . --run \"$pattern\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "slash inside parentheses is not a level separator and the dynamic pattern is skipped, not invalid",
			script:      "go test . -run '^(TestReal/${lang}|TestReal)$' -count=1",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "slash inside parentheses via a shell variable is skipped as dynamic, not invalid",
			script:      "pattern=\"^(TestReal/${lang}|TestReal)$\"\ngo test . --run \"$pattern\" -count=1",
			wantNames:   nil,
			wantChecked: 0,
		},
	}
	for _, tc := range cases {
		script := "          " + strings.ReplaceAll(tc.script, "\n", "\n          ") + "\n"
		data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n" + script)
		defined := map[string]bool{"TestReal": true}
		sortedNames := []string{"TestReal"}
		findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if checked != tc.wantChecked {
			t.Fatalf("%s: checked = %d, want %d (findings = %+v)", tc.name, checked, tc.wantChecked, findings)
		}
		var gotNames []string
		for _, f := range findings {
			if strings.Contains(f.String(), "invalid regexp") {
				t.Fatalf("%s: unexpected invalid-regexp finding: %s", tc.name, f.String())
			}
			gotNames = append(gotNames, f.Name)
		}
		if len(gotNames) != len(tc.wantNames) {
			t.Fatalf("%s: findings = %+v, want names %q", tc.name, findings, tc.wantNames)
		}
		for i := range tc.wantNames {
			if gotNames[i] != tc.wantNames[i] {
				t.Fatalf("%s: findings = %+v, want names %q", tc.name, findings, tc.wantNames)
			}
		}
	}
}

func TestAuditWorkflowRootSelectorRequiresRootDefinition(t *testing.T) {
	data := []byte("jobs:\n  check:\n    steps:\n      - run: go test . -run '^TestMoved$'\n")
	defined := map[string]bool{"TestMoved": true}
	findings, checked, err := auditWorkflowFileScoped("ci.yml", data, defined, []string{"TestMoved"}, map[string]bool{"TestRoot": true})
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 || len(findings) != 1 || findings[0].Name != "TestMoved" {
		t.Fatalf("moved root test passed silently: checked=%d findings=%+v", checked, findings)
	}
}

func TestAuditWorkflowTaggedRootSelectorRequiresRootDefinition(t *testing.T) {
	for _, command := range []string{
		"go test -tags gts_parsercorephase0 . -run '^TestMoved$'",
		"GOMAXPROCS=1 go test -tags 'gts_parsercorephase0 gts_derivation_set_census' . -run '^TestMoved$' -count=1",
		"go test -count=1 -tags gts_parsercorephase0 . -run '^TestMoved$'",
		"go test -tags gts_parsercorephase0 . \\\n            -run '^TestMoved$'",
	} {
		data := []byte("jobs:\n  check:\n    steps:\n      - run: |\n          " + command + "\n")
		defined := map[string]bool{"TestMoved": true}
		findings, checked, err := auditWorkflowFileScoped("ci.yml", data, defined, []string{"TestMoved"}, map[string]bool{"TestRoot": true})
		if err != nil {
			t.Fatal(err)
		}
		if checked != 1 || len(findings) != 1 || findings[0].Name != "TestMoved" {
			t.Fatalf("%q: tagged root selector passed silently: checked=%d findings=%+v", command, checked, findings)
		}
	}
}

func TestRootTestCommandReIgnoresOtherPackages(t *testing.T) {
	for _, command := range []string{
		"go test -tags gts_parsercorephase0 ./internal/parsercorephase0 -run '^TestX$'",
		"go test ./grammars -run '^TestX$'",
		"go test -tags x ./... -run '^TestX$'",
	} {
		if rootTestCommandRe.MatchString(command) {
			t.Fatalf("%q matched as a root-package command", command)
		}
	}
}

func TestAuditWorkflowContinuedRootSelectorRequiresRootDefinition(t *testing.T) {
	data := []byte("jobs:\n  check:\n    steps:\n      - run: |\n          GOWORK=off go test . \\\n            -run '^TestMoved$' \\\n            -count=1\n")
	defined := map[string]bool{"TestMoved": true}
	findings, checked, err := auditWorkflowFileScoped("ci.yml", data, defined, []string{"TestMoved"}, map[string]bool{"TestRoot": true})
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 || len(findings) != 1 || findings[0].Name != "TestMoved" {
		t.Fatalf("continued root selector passed silently: checked=%d findings=%+v", checked, findings)
	}
}

func TestAuditWorkflowFilePassesWhenAllNamesResolve(t *testing.T) {
	data := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          go test . -run '^(TestReal|TestAlsoReal)$' -count=1
`)
	defined := map[string]bool{"TestReal": true, "TestAlsoReal": true}
	sortedNames := []string{"TestAlsoReal", "TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 || len(findings) != 0 {
		t.Fatalf("checked=%d findings=%+v", checked, findings)
	}
}

func TestAuditWorkflowFileHandlesPhase0StyleList(t *testing.T) {
	data := []byte("jobs:\n" +
		"  phase0_tagged_suite:\n" +
		"    steps:\n" +
		"      - name: Tagged tests\n" +
		"        run: |\n" +
		"          set -euo pipefail\n" +
		"          tests='\n" +
		"          TestReal\n" +
		"          TestGhost\n" +
		"          '\n" +
		"          pattern=\"^($(printf '%s' \"$tests\" | tr -s '[:space:]' '\\n' | sed '/^$/d' | paste -sd'|'))\\$\"\n" +
		"          go test . -run \"$pattern\" -count=1\n")
	defined := map[string]bool{"TestReal": true}
	sortedNames := []string{"TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Fatalf("checked = %d", checked)
	}
	if len(findings) != 1 || findings[0].Name != "TestGhost" {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestAuditWorkflowFileIgnoresBacktickDocExample(t *testing.T) {
	// Mirrors ci.yml's admission_route_equality_fuzz job: a real -run
	// invocation plus a step-summary echo line that quotes an illustrative
	// (and here, deliberately stale) command inside backticks. Only the
	// real invocation may be checked.
	data := []byte(`
jobs:
  example_job:
    steps:
      - name: fuzz
        run: |
          set -euo pipefail
          go test . -run '^TestReal$' -count=1
          echo "` + "`" + `go test . -run '^TestGhostOnlyInDocs$' -count=1` + "`" + ` exited with status ${status}"
`)
	defined := map[string]bool{"TestReal": true}
	sortedNames := []string{"TestReal"}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 1 {
		t.Fatalf("checked = %d, want 1 (only the real -run invocation, not the doc example)", checked)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none (TestGhostOnlyInDocs must not surface from the backtick doc line)", findings)
	}
}

func TestAuditWorkflowFileSkipsMatrixDrivenPatterns(t *testing.T) {
	data := []byte(`
jobs:
  example_job:
    strategy:
      matrix:
        include:
          - name: shard0
    steps:
      - name: matrix run
        run: |
          go test . -race -run '^${{ matrix.target }}$'
`)
	defined := map[string]bool{}
	findings, checked, err := auditWorkflowFile("fake.yml", data, defined, nil)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 0 || len(findings) != 0 {
		t.Fatalf("checked=%d findings=%+v, want fully skipped", checked, findings)
	}
}

func TestRunStaleRunNamesCheckEndToEnd(t *testing.T) {
	dir := t.TempDir()
	workflowsDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(workflowsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package pkg\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "real_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	staleWorkflow := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          go test . -run '^(TestReal|TestRenamedAwayLongAgo)$' -count=1
`)
	if err := os.WriteFile(filepath.Join(workflowsDir, "ci.yml"), staleWorkflow, 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := runStaleRunNamesCheck(filepath.Join(workflowsDir, "*.yml"), dir, &out)
	if err == nil {
		t.Fatal("expected an error for the deliberately stale name")
	}
	if !strings.Contains(err.Error(), "1 -run/--run reference") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(out.String(), "TestRenamedAwayLongAgo") {
		t.Fatalf("output = %q", out.String())
	}

	// Fixing the reference makes the same check pass cleanly.
	fixedWorkflow := []byte(`
jobs:
  example_job:
    steps:
      - name: run tests
        run: |
          go test . -run '^TestReal$' -count=1
`)
	if err := os.WriteFile(filepath.Join(workflowsDir, "ci.yml"), fixedWorkflow, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runStaleRunNamesCheck(filepath.Join(workflowsDir, "*.yml"), dir, &out); err != nil {
		t.Fatalf("unexpected error after fix: %v (output: %s)", err, out.String())
	}
}

// MINOR 4: a gate that compares nothing must fail. When every pattern
// is dynamic or unresolved the checked count is 0, and the audit must
// report that instead of passing with "no stale references found".
// main turns this error into a non-zero exit.
func TestRunStaleRunNamesCheckFailsWhenNothingChecked(t *testing.T) {
	dir := t.TempDir()
	workflowsDir := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(workflowsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package pkg\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "real_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// The only -run pattern is an unresolved shell variable, so it is
	// skipped as dynamic and nothing is checked.
	workflow := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          go test . -run \"$pattern\" -count=1\n")
	if err := os.WriteFile(filepath.Join(workflowsDir, "ci.yml"), workflow, 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := runStaleRunNamesCheck(filepath.Join(workflowsDir, "*.yml"), dir, &out)
	if err == nil {
		t.Fatalf("expected an error when zero patterns were checked, output = %q", out.String())
	}
	if !strings.Contains(err.Error(), "checked 0 -run/--run pattern(s)") {
		t.Fatalf("error = %v, want it to report checked 0 patterns", err)
	}
	if !strings.Contains(err.Error(), "compared nothing") {
		t.Fatalf("error = %v, want it to say the audit compared nothing", err)
	}
	if strings.Contains(out.String(), "no stale references found") {
		t.Fatalf("output = %q, must not claim success when nothing was checked", out.String())
	}
}

// NIT 4: the zero-checked failure must not claim every pattern was
// skipped when the workflows contain no -run/--run pattern at all.
// Both cases fail; only the wording differs.
func TestRunStaleRunNamesCheckZeroCheckedMessages(t *testing.T) {
	cases := []struct {
		name     string
		workflow string
		want     string
		notWant  string
	}{
		{
			name:     "no -run pattern at all gets the found-no-pattern text",
			workflow: "jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          go test ./... -count=1\n",
			want:     "found no -run/--run pattern in 1 workflow file(s), so the audit compared nothing and cannot pass",
			notWant:  "every pattern was skipped",
		},
		{
			name:     "only a dynamic pattern gets the every-pattern-skipped text",
			workflow: "jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          go test . -run \"$pattern\" -count=1\n",
			want:     "checked 0 -run/--run pattern(s) across 1 workflow file(s): every pattern was skipped as dynamic or unresolved, so the audit compared nothing and cannot pass",
			notWant:  "found no -run/--run pattern",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			workflowsDir := filepath.Join(dir, ".github", "workflows")
			if err := os.MkdirAll(workflowsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			src := "package pkg\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) {}\n"
			if err := os.WriteFile(filepath.Join(dir, "real_test.go"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workflowsDir, "ci.yml"), []byte(tc.workflow), 0o644); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := runStaleRunNamesCheck(filepath.Join(workflowsDir, "*.yml"), dir, &out)
			if err == nil {
				t.Fatalf("expected an error when zero patterns were checked, output = %q", out.String())
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Fatalf("error = %v, must not contain %q", err, tc.notWant)
			}
			if strings.Contains(out.String(), "no stale references found") {
				t.Fatalf("output = %q, must not claim success when nothing was checked", out.String())
			}
		})
	}
}

func TestHasPrefixMatch(t *testing.T) {
	names := []string{"TestAlpha", "TestBeta", "TestBetaExtra", "TestGamma"}
	sort.Strings(names)
	if !hasPrefixMatch(names, "TestBeta") {
		t.Fatal("expected a prefix match for TestBeta")
	}
	if hasPrefixMatch(names, "TestDelta") {
		t.Fatal("did not expect a prefix match for TestDelta")
	}
}

func TestAuditWorkflowFileScopesExplicitPackageSelectors(t *testing.T) {
	byPackage := map[string]map[string]bool{
		".":               {"TestInRoot": true},
		"internal/engine": {"TestInEngine": true},
		"grammars":        {"TestInGrammars": true},
		"cgo_harness":     {"TestInCgoHarness": true},
		"otherpkg":        {"TestInOther": true},
	}
	defined := map[string]bool{
		"TestInRoot":       true,
		"TestInEngine":     true,
		"TestInGrammars":   true,
		"TestInCgoHarness": true,
		"TestInOther":      true,
	}
	sorted := sortedKeys(defined)

	passWorkflow := []byte(`
jobs:
  scoped_pass:
    steps:
      - run: go test ./internal/engine -run '^TestInEngine$' -count=1
      - run: go test ./grammars/ -tags gotreesitter_no_copyleft -run '^TestInGrammars$' -count=1
      - run: |
          bash cgo_harness/docker/run_parity_in_docker.sh \
            -- "cd /workspace/cgo_harness && go test -tags 'a b' -run '^TestInCgoHarness$' -count=1 ."
      - working-directory: cgo_harness
        run: go test . -run '^TestInCgoHarness$' -count=1
      - run: go test ./internal/engine ./grammars -run '^(TestInEngine|TestInGrammars)$' -count=1
      - run: bash cgo_harness/docker/run_parity_in_docker.sh --run '^TestInCgoHarness$'
`)
	findings, checked, err := auditWorkflowFileByPackage("ci.yml", passWorkflow, defined, sorted, byPackage)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 6 || len(findings) != 0 {
		t.Fatalf("scoped pass workflow failed: checked=%d findings=%+v", checked, findings)
	}

	failCases := []struct {
		name    string
		yaml    string
		wantPkg string
		wantSym string
	}{
		{
			name:    "moved_out_of_internal_engine",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test ./internal/engine -run '^TestInOther$' -count=1\n",
			wantPkg: "internal/engine",
			wantSym: "TestInOther",
		},
		{
			name:    "continued_multiline_internal_engine_miss",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: |\n          GOWORK=off go test ./internal/engine \\\n            -run '^TestInOther$' \\\n            -count=1\n",
			wantPkg: "internal/engine",
			wantSym: "TestInOther",
		},
		{
			name:    "trailing_slash_package_miss",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test ./grammars/ -tags gotreesitter_no_copyleft -run '^TestInEngine$' -count=1\n",
			wantPkg: "grammars",
			wantSym: "TestInEngine",
		},
		{
			name:    "empty_target_package_fails_closed",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test ./no_tests_here -run '^TestInEngine$' -count=1\n",
			wantPkg: "no_tests_here",
			wantSym: "TestInEngine",
		},
		{
			name:    "working_directory_cgo_harness_miss",
			yaml:    "jobs:\n  j:\n    steps:\n      - working-directory: cgo_harness\n        run: go test . -run '^TestInRoot$' -count=1\n",
			wantPkg: "cgo_harness",
			wantSym: "TestInRoot",
		},
		{
			name:    "root_with_stderr_redirection_rejects_other_pkg",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test . -run '^TestInOther$' 2>&1\n",
			wantPkg: ".",
			wantSym: "TestInOther",
		},
		{
			name:    "engine_with_file_and_fd_redirections_rejects_other_pkg",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test ./internal/engine -run '^TestInOther$' -v > /tmp/out.log 2>&1 | tee /tmp/copy.log\n",
			wantPkg: "internal/engine",
			wantSym: "TestInOther",
		},
		{
			name:    "root_with_mid_command_redirection_rejects_other_pkg",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test &> /tmp/all.log . -run '^TestInOther$' <<< 'input'\n",
			wantPkg: ".",
			wantSym: "TestInOther",
		},
		{
			name:    "engine_with_cmd_subst_redirection_target_stays_scoped",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test >$(mktemp -t gts.XXXXXX) ./internal/engine -run '^TestInOther$'\n",
			wantPkg: "internal/engine",
			wantSym: "TestInOther",
		},
		{
			name:    "engine_with_nested_subshell_in_cmd_subst_redirection_stays_scoped",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test >$( (mktemp) ) ./internal/engine -run '^TestInOther$'\n",
			wantPkg: "internal/engine",
			wantSym: "TestInOther",
		},
		{
			name:    "multi_package_union_rejects_third_pkg",
			yaml:    "jobs:\n  j:\n    steps:\n      - run: go test ./internal/engine ./grammars -run '^(TestInEngine|TestInOther)$' -count=1\n",
			wantPkg: "grammars, internal/engine",
			wantSym: "TestInOther",
		},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			got, checked, err := auditWorkflowFileByPackage("ci.yml", []byte(tc.yaml), defined, sorted, byPackage)
			if err != nil {
				t.Fatal(err)
			}
			if checked != 1 || len(got) != 1 {
				t.Fatalf("checked=%d findings=%+v, want 1 finding", checked, got)
			}
			if got[0].Name != tc.wantSym || got[0].Package != tc.wantPkg {
				t.Fatalf("finding = %+v, want Name=%q Package=%q", got[0], tc.wantSym, tc.wantPkg)
			}
		})
	}
}

// MINOR 1: a "$name" inside single quotes is not expanded by the shell,
// so it names a test that cannot exist and must be reported. The same
// text inside double quotes is a shell expansion and stays skipped.
func TestAuditWorkflowSingleQuotedDollarNameIsLiteral(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "single-quoted dollar name is reported",
			script:      "go test . -run '^TestParity_$lang$' -count=1",
			wantNames:   []string{"TestParity_lang"},
			wantChecked: 1,
		},
		{
			name:        "single-quoted dollar name in one alternative is reported",
			script:      "go test . -run '^TestReal$|^TestGhost_$x$' -count=1",
			wantNames:   []string{"TestGhost_x"},
			wantChecked: 1,
		},
		{
			name:        "double-quoted dollar name is still skipped",
			script:      `go test . -run "^TestParity_$lang$" -count=1`,
			wantNames:   nil,
			wantChecked: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

func TestExpandPatternSlashAlternatives(t *testing.T) {
	cases := []struct {
		pattern string
		want    []alt
	}{
		{
			pattern: `^(TestGhost/sub|TestReal)$`,
			want:    []alt{{text: "TestGhost", kind: altExact}, {text: "TestReal", kind: altExact}},
		},
		{
			pattern: `^Test[/]Ghost$`,
			want:    []alt{{text: "Test/Ghost", kind: altExact}},
		},
		{
			pattern: `^TestReal(/sub)$`,
			want:    []alt{{text: "TestReal/sub", kind: altNeverMatch}},
		},
		{
			pattern: `^TestReal(/sub|/other)$`,
			want:    []alt{{text: "TestReal/sub", kind: altNeverMatch}, {text: "TestReal/other", kind: altNeverMatch}},
		},
		{
			pattern: `^(TestReal|(TestReal2/x|TestGhost2))$`,
			want:    []alt{{text: "TestReal", kind: altExact}, {text: "TestReal2/x", kind: altNeverMatch}, {text: "TestGhost2", kind: altExact}},
		},
		{
			pattern: `^(TestReal|/sub)$`,
			want:    []alt{{text: "TestReal", kind: altExact}, {text: "/sub", kind: altNeverMatch}},
		},
		{
			pattern: `^TestReal(/sub)?$`,
			want:    []alt{{text: "TestReal", kind: altExact}},
		},
	}
	for _, tc := range cases {
		alts, err := expandPattern(tc.pattern)
		if err != nil {
			t.Fatalf("%q: %v", tc.pattern, err)
		}
		if len(alts) != len(tc.want) {
			t.Fatalf("%q: alts = %+v, want %+v", tc.pattern, alts, tc.want)
		}
		for i := range tc.want {
			if alts[i].text != tc.want[i].text || alts[i].kind != tc.want[i].kind {
				t.Fatalf("%q: alts = %+v, want %+v", tc.pattern, alts, tc.want)
			}
		}
	}
}

// MINOR 2: an alternative containing '/' must not simply be dropped.
// Name/sub checks the top-level Name, a character-class '/' is reported
// whole as before, and Name(/...)? checks Name (and passes when it exists).
//
// MINOR 5: a '/' inside a group can never match a top-level test unless
// the slash part is optional. A mandatory suffix group
// ('^TestReal(/sub)$'), a mandatory suffix alternation, a nested group
// ('^(TestReal|(TestReal2/x|TestGhost2))$'), and an alternative starting
// with '/' ('^(TestReal|/sub)$') therefore report the full alternative
// as one that can never match, while '^TestReal(/sub)?$' still checks
// TestReal and passes when it exists.
func TestAuditWorkflowSlashAlternativesCheckTopLevelName(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
		wantReason  string
	}{
		{
			name:        "grouped subtest alternative reports the top-level name",
			script:      "go test . -run '^(TestGhost/sub|TestReal)$' -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "character class slash is reported whole",
			script:      "go test . -run '^Test[/]Ghost$' -count=1",
			wantNames:   []string{"Test/Ghost"},
			wantChecked: 1,
		},
		{
			name:        "optional subtest part checks the top-level name and passes when it exists",
			script:      "go test . -run '^TestReal(/.*)?$' -count=1",
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name:        "mandatory suffix subtest group reports the full alternative",
			script:      "go test . -run '^TestReal(/sub)$' -count=1",
			wantNames:   []string{"TestReal/sub"},
			wantChecked: 1,
			wantReason:  "can never match a top-level test",
		},
		{
			name:        "mandatory suffix subtest alternation reports each full alternative",
			script:      "go test . -run '^TestReal(/sub|/other)$' -count=1",
			wantNames:   []string{"TestReal/sub", "TestReal/other"},
			wantChecked: 1,
			wantReason:  "can never match a top-level test",
		},
		{
			name:        "nested group slash reports the full alternative and the ghost sibling",
			script:      "go test . -run '^(TestReal|(TestReal2/x|TestGhost2))$' -count=1",
			wantNames:   []string{"TestReal2/x", "TestGhost2"},
			wantChecked: 1,
			wantReason:  "can never match a top-level test",
		},
		{
			name:        "alternative starting with slash reports the slash alternative",
			script:      "go test . -run '^(TestReal|/sub)$' -count=1",
			wantNames:   []string{"/sub"},
			wantChecked: 1,
			wantReason:  "can never match a top-level test",
		},
		{
			name:        "optional literal subtest part checks the top-level name and passes when it exists",
			script:      "go test . -run '^TestReal(/sub)?$' -count=1",
			wantNames:   nil,
			wantChecked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
			if tc.wantReason != "" {
				var reasons string
				for _, f := range findings {
					reasons += f.Reason + "\n"
				}
				if !strings.Contains(reasons, tc.wantReason) {
					t.Fatalf("findings = %+v, want a reason containing %q", findings, tc.wantReason)
				}
			}
		})
	}
}

// BLOCKER 1: single quotes inside an open double-quoted region are
// literal characters there, so the outer shell expands "$name" in
// `-run '$pattern'` (ci.yml parity-cgo). Only a top-level single-quoted
// argument keeps the earlier MINOR 1 behaviour.
func TestAuditWorkflowSingleQuotesInsideDoubleQuotesAreExpanded(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name: "exact ci.yml line inside double quotes is skipped as dynamic",
			script: "pattern=\"^($(printf '%s' \"$tests\" | tr ' ' '|'))$\"\n" +
				"          GOMAXPROCS=1 bash cgo_harness/docker/run_parity_in_docker.sh \\\n" +
				"          --no-build --label \"ci-lexer-regressions-$grammar\" \\\n" +
				"          -- \"cd /workspace/cgo_harness && GOWORK=off GTS_PARITY_REPO_ROOT=/tmp/grammar_parity go test . -tags treesitter_c_parity -run '$pattern' -count=1 -timeout=8m -v\" \\\n" +
				"          | tee \"$log\"",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "nested single-quoted variable resolves like double-quoted",
			script:      "pattern='^TestGhost$'\n          bash x.sh -- \"cd /w && go test . -run '$pattern' -count=1 -v\"",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "nested single-quoted variable passes for a defined name",
			script:      "pattern='^TestReal$'\n          bash x.sh -- \"cd /w && go test . -run '$pattern' -count=1 -v\"",
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name:        "escaped double quotes do not close the enclosing double quotes",
			script:      "pattern='^TestGhost$'\n          bash x.sh -- \"echo \\\"hi\\\" && go test . -run '$pattern' -count=1 -v\"",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "top-level single-quoted dollar name is still reported",
			script:      "go test . -run '^TestParity_$lang$' -count=1",
			wantNames:   []string{"TestParity_lang"},
			wantChecked: 1,
		},
		{
			name:        "single-quoted dollar name after a closed double-quoted region is still reported",
			script:      "bash x.sh -- \"echo hi\" && go test . -run '^TestParity_$lang$' -count=1",
			wantNames:   []string{"TestParity_lang"},
			wantChecked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// MINOR 2: a double-quoted "$name" inside a single-quoted argument of
// `bash -c`, `sh -c` or `eval` is expanded by the inner shell, so it
// must not be forced to single-quoted (literal) treatment -- doing so
// reported the variable name itself ("P") as a stale test. The real
// name named by the variable (TestReal here) yields no finding: either
// the variable resolves to it and is checked, or it cannot be resolved
// statically and the pattern is skipped as dynamic. A literal name in
// the same position is still reported.
func TestAuditWorkflowDoubleQuotedVarInsideSingleQuotedCommand(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "bash -c single-quoted command expands double-quoted variable",
			script:      "export P='^TestReal$'\n          bash -c 'go test . -run \"$P\" -count=1'",
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name:        "sh -c single-quoted command expands double-quoted variable",
			script:      "pattern='^TestReal$'\n          env P=\"$pattern\" sh -c 'cd /tmp && go test . -run \"$P\" -count=1'",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "eval single-quoted command expands double-quoted variable",
			script:      "P='^TestReal$'\n          eval 'go test . -run \"$P\" -count=1'",
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name:        "literal name inside bash -c single quotes is still reported",
			script:      "bash -c 'go test . -run \"^TestGhost$\" -count=1'",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// NIT 5: an `export NAME=value` assignment records NAME just like a
// plain assignment, so a later `-run "$NAME"` (including inside
// `bash -c '...'`, which is how the variable reaches the inner shell)
// is checked rather than skipped as unresolved. `export NAME` without
// a value records nothing.
func TestExtractScriptVarsExportPrefix(t *testing.T) {
	script := "export P='^TestGhost$'\n" +
		"export\tQ=\"^TestReal$\"\n" +
		"export  R='^TestOther$'\n" +
		"export S\n" +
		"plain='^TestPlain$'\n"
	sv := extractScriptVars(script)
	if sv.byName["P"] != "^TestGhost$" {
		t.Fatalf("byName[P] = %q, want %q", sv.byName["P"], "^TestGhost$")
	}
	if sv.byName["Q"] != "^TestReal$" {
		t.Fatalf("byName[Q] = %q, want %q", sv.byName["Q"], "^TestReal$")
	}
	if sv.byName["R"] != "^TestOther$" {
		t.Fatalf("byName[R] = %q, want %q", sv.byName["R"], "^TestOther$")
	}
	if sv.byName["plain"] != "^TestPlain$" {
		t.Fatalf("byName[plain] = %q, want %q", sv.byName["plain"], "^TestPlain$")
	}
	if v, ok := sv.byName["S"]; ok {
		t.Fatalf("byName[S] = %q, want absent for `export S` without a value", v)
	}
}

func TestAuditWorkflowExportAssignmentResolvesVariable(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "export single-quoted ghost inside bash -c is reported",
			script:      "export P='^TestGhost$'\n          bash -c 'go test . -run \"$P\"'",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "export single-quoted real name inside bash -c is checked clean",
			script:      "export P='^TestReal$'\n          bash -c 'go test . -run \"$P\"'",
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name:        "export double-quoted ghost with extra spaces is reported",
			script:      "export   P=\"^TestGhost$\"\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "export tab-separated ghost is reported",
			script:      "export\tP='^TestGhost$'\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "export without a value stays unresolved and is skipped",
			script:      "export P\n          go test . -run \"$P\"",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "export without a value inside bash -c stays unresolved and is skipped",
			script:      "export P\n          bash -c 'go test . -run \"$P\"'",
			wantNames:   nil,
			wantChecked: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// NIT R5: a case-arm assignment with an `export` prefix is collected
// exactly like the same assignment without one. Following the existing
// case-arm handling, the arm's test names form one combined block and a
// later reference to the variable resolves through that sole block.
func TestExtractScriptVarsCaseArmExportPrefix(t *testing.T) {
	cases := []struct {
		name   string
		script string
	}{
		{
			name:   "case arm without export",
			script: "case \"$x\" in\n" + "a) P='TestGhost' ;;\n" + "esac\n",
		},
		{
			name:   "case arm with export",
			script: "case \"$x\" in\n" + "a) export P='TestGhost' ;;\n" + "esac\n",
		},
		{
			name:   "case arm with export and tab",
			script: "case \"$x\" in\n" + "a) export\tP='TestGhost' ;;\n" + "esac\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sv := extractScriptVars(tc.script)
			if len(sv.blocks) != 1 {
				t.Fatalf("blocks = %v, want one combined case-arm block", sv.blocks)
			}
			want := "^(TestGhost)$"
			if sv.blocks[0] != want {
				t.Fatalf("blocks[0] = %q, want %q", sv.blocks[0], want)
			}
			pattern, skip, reason := resolveContent("$P", sv)
			if skip {
				t.Fatalf("unexpected skip: %s", reason)
			}
			if pattern != want {
				t.Fatalf("pattern = %q, want %q", pattern, want)
			}
		})
	}
}

// The multi-line block pattern is unanchored, so an `export` prefix on a
// block assignment resolves through the match starting at the variable
// name itself.
func TestExtractScriptVarsExportMultiLineBlock(t *testing.T) {
	script := "export tests='\n" +
		"TestGhost\n" +
		"'\n"
	sv := extractScriptVars(script)
	want := "^(TestGhost)$"
	if sv.byName["tests"] != want {
		t.Fatalf("byName[tests] = %q, want %q", sv.byName["tests"], want)
	}
	if len(sv.blocks) != 1 || sv.blocks[0] != want {
		t.Fatalf("blocks = %v, want [%q]", sv.blocks, want)
	}
}

// R7-1(a): extractScriptVars records which names were assigned with
// `export`, including a bare `export NAME` line after a plain assignment
// of NAME (recorded with no value of its own), so a quoted heredoc body
// can fall back to an exported outer value.
func TestExtractScriptVarsExportedNames(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		exported    []string
		notExported []string
	}{
		{
			name:     "export single-quoted assignment",
			script:   "export P='^TestGhost$'\n",
			exported: []string{"P"},
		},
		{
			name:     "export double-quoted assignment",
			script:   "export P=\"^TestGhost$\"\n",
			exported: []string{"P"},
		},
		{
			name:     "bare export after plain assignment",
			script:   "P='^TestGhost$'\nexport P\n",
			exported: []string{"P"},
		},
		{
			name:     "bare export of several names after plain assignments",
			script:   "P='^TestGhost$'\nQ='^TestReal$'\nexport P Q\n",
			exported: []string{"P", "Q"},
		},
		{
			name:        "plain assignment is not exported",
			script:      "P='^TestGhost$'\n",
			notExported: []string{"P"},
		},
		{
			name:     "export multi-line block assignment",
			script:   "export tests='\nTestGhost\n'\n",
			exported: []string{"tests"},
		},
		{
			name:     "export case-arm assignment",
			script:   "a) export P='TestGhost' ;;\n",
			exported: []string{"P"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sv := extractScriptVars(tc.script)
			for _, name := range tc.exported {
				if !sv.exported[name] {
					t.Fatalf("exported[%s] = false, want true (exported = %v, byName = %v)", name, sv.exported, sv.byName)
				}
			}
			for _, name := range tc.notExported {
				if sv.exported[name] {
					t.Fatalf("exported[%s] = true, want false (exported = %v)", name, sv.exported)
				}
			}
		})
	}
}

// NIT R5: an exported case-arm assignment resolves a later -run exactly
// like the same assignment without `export`: the arm's names form the
// sole block that the variable resolves through, so TestGhost is
// reported and TestReal is checked clean.
func TestAuditWorkflowCaseArmExportAssignmentResolvesVariable(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "case arm without export ghost is reported",
			script:      "case \"$x\" in\n          a) P='TestGhost' ;;\n          esac\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "case arm with export ghost is reported",
			script:      "case \"$x\" in\n          a) export P='TestGhost' ;;\n          esac\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "case arm with export real name is checked clean",
			script:      "case \"$x\" in\n          a) export P='TestReal' ;;\n          esac\n          go test . -run \"$P\" -count=1",
			wantNames:   nil,
			wantChecked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// NIT R6: assignment-shaped lines inside a heredoc body are data for
// the command on the opening line, not assignments of the outer shell,
// so variable collection skips the body up to and including the exact
// delimiter line (with leading tabs stripped for the <<- form). A <<
// inside quotes, in an arithmetic shift, or in a here-string does not
// open a heredoc.
func TestExtractScriptVarsHeredocBodySkipped(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   map[string]string
		absent []string
	}{
		{
			name:   "export assignment inside quoted heredoc",
			script: "cat > x.sh <<'EOF'\n" + "export P='^TestGhost$'\n" + "EOF\n",
			absent: []string{"P"},
		},
		{
			name:   "plain assignment inside bare heredoc",
			script: "cat <<EOF\n" + "P='^TestGhost$'\n" + "EOF\n",
			absent: []string{"P"},
		},
		{
			name:   "double-quoted heredoc opener, assignment after end",
			script: "cat <<\"EOF\"\n" + "P='^TestGhost$'\n" + "EOF\n" + "Q='^TestAfter$'\n",
			want:   map[string]string{"Q": "^TestAfter$"},
			absent: []string{"P"},
		},
		{
			name:   "blank between operator and word",
			script: "cat << EOF\n" + "P='^TestGhost$'\n" + "EOF\n" + "Q='^TestAfter$'\n",
			want:   map[string]string{"Q": "^TestAfter$"},
			absent: []string{"P"},
		},
		{
			name:   "assignment before heredoc is not overwritten by body",
			script: "P='^TestBefore$'\n" + "cat <<EOF\n" + "P='^TestGhost$'\n" + "EOF\n",
			want:   map[string]string{"P": "^TestBefore$"},
		},
		{
			name:   "assignment after heredoc end line is used",
			script: "cat <<'EOF'\n" + "P='^TestGhost$'\n" + "EOF\n" + "P='^TestAfter$'\n",
			want:   map[string]string{"P": "^TestAfter$"},
		},
		{
			name:   "dash form with tab-indented end line",
			script: "cat <<-EOF\n" + "P='^TestGhost$'\n" + "\tEOF\n" + "P='^TestAfter$'\n",
			want:   map[string]string{"P": "^TestAfter$"},
		},
		{
			name:   "dash form with quoted word and tab-indented end line",
			script: "cat <<-'EOF'\n" + "P='^TestGhost$'\n" + "\tEOF\n" + "Q='^TestAfter$'\n",
			want:   map[string]string{"Q": "^TestAfter$"},
			absent: []string{"P"},
		},
		{
			name:   "quoted operator does not start a heredoc",
			script: "echo '<<EOF'\n" + "P='^TestReal$'\n" + "echo \"<<EOF\"\n" + "Q='^TestOther$'\n",
			want:   map[string]string{"P": "^TestReal$", "Q": "^TestOther$"},
		},
		{
			name:   "arithmetic shift does not start a heredoc",
			script: "echo $((1<<2))\n" + "P='^TestReal$'\n" + "x=$((1<<2))\n" + "Q='^TestOther$'\n" + "((y = 1 << 2))\n" + "R='^TestThird$'\n",
			want:   map[string]string{"P": "^TestReal$", "Q": "^TestOther$", "R": "^TestThird$"},
		},
		{
			name:   "here-string does not start a heredoc",
			script: "cat <<<\"$x\"\n" + "P='^TestReal$'\n",
			want:   map[string]string{"P": "^TestReal$"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sv := extractScriptVars(tc.script)
			for name, want := range tc.want {
				if sv.byName[name] != want {
					t.Fatalf("byName[%s] = %q, want %q (all = %v)", name, sv.byName[name], want, sv.byName)
				}
			}
			for _, name := range tc.absent {
				if v, ok := sv.byName[name]; ok {
					t.Fatalf("byName[%s] = %q, want absent (heredoc body must be skipped)", name, v)
				}
			}
		})
	}
}

// NIT R6: an assignment-shaped line inside a heredoc body must not
// resolve a later outer -run: the outer shell never sets that variable
// from the body, so the pattern stays unresolved (0 checked, no
// finding). Assignments before the heredoc and after its end line are
// still used, and a << inside quotes or an arithmetic shift does not
// start a heredoc.
func TestAuditWorkflowHeredocAssignmentNotResolved(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name:        "export assignment inside quoted heredoc is not used",
			script:      "cat > x.sh <<'EOF'\n          export P='^TestGhost$'\n          EOF\n          go test . -run \"$P\" -count=1",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "plain assignment inside quoted heredoc is not used",
			script:      "cat > x.sh <<'EOF'\n          P='^TestGhost$'\n          EOF\n          go test . -run \"$P\" -count=1",
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name:        "assignment before heredoc is still used",
			script:      "P='^TestGhost$'\n          cat <<EOF\n          P='^TestReal$'\n          EOF\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "assignment after heredoc end line is still used",
			script:      "cat <<'EOF'\n          P='^TestReal$'\n          EOF\n          P='^TestGhost$'\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "dash heredoc with tab-indented end line, assignment after is used",
			script:      "cat <<-EOF\n          P='^TestReal$'\n          \tEOF\n          P='^TestGhost$'\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "quoted operator does not start a heredoc",
			script:      "echo '<<EOF'\n          P='^TestGhost$'\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name:        "arithmetic shift does not start a heredoc",
			script:      "echo $((1<<2))\n          P='^TestGhost$'\n          go test . -run \"$P\" -count=1",
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + tc.script + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// NIT 3: one case per heredoc-scanner rule -- a << in a comment, an
// escaped quote inside double quotes before a <<, <<\EOF, two openers
// on one line (both bodies skipped, in order), an end line that must
// equal the word exactly, a backslash outside quotes, ';' as a word
// break, and carriage returns on the opener and end lines. Each case
// fails if its rule is dropped. The <<< and $(( rules were removed as
// redundant (see heredocOpeners); the existing here-string and
// arithmetic cases in TestExtractScriptVarsHeredocBodySkipped cover
// those shapes.
func TestExtractScriptVarsHeredocScannerRules(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   map[string]string
		absent []string
	}{
		{
			name: "opener in a comment does not open",
			script: `# cat <<EOF
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want: map[string]string{"P": "^TestGhost$", "Q": "^TestReal$"},
		},
		{
			name: "opener after code in a comment does not open",
			script: `echo hi # cat <<EOF
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want: map[string]string{"P": "^TestGhost$", "Q": "^TestReal$"},
		},
		{
			name: "escaped quote inside double quotes before opener",
			script: `echo "a\"<<EOF"
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want: map[string]string{"P": "^TestGhost$", "Q": "^TestReal$"},
		},
		{
			name: "backslash-escaped delimiter word",
			script: `cat <<\EOF
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name: "quoted parts in bare delimiter word",
			script: `cat <<E"O"F
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name: "two openers on one line both bodies skipped in order",
			script: `cat <<A; cat <<B
P='^TestGhost$'
A
Q='^TestSecond$'
B
R='^TestReal$'
`,
			want:   map[string]string{"R": "^TestReal$"},
			absent: []string{"P", "Q"},
		},
		{
			name: "same delimiter twice on one line",
			script: `cat <<EOF; cat <<EOF
P='^TestGhost$'
EOF
Q='^TestSecond$'
EOF
R='^TestReal$'
`,
			want:   map[string]string{"R": "^TestReal$"},
			absent: []string{"P", "Q"},
		},
		{
			name: "end line with trailing space does not end body",
			script: `cat <<EOF
P='^TestGhost$'
EOF 
Q='^TestSecond$'
EOF
R='^TestReal$'
`,
			want:   map[string]string{"R": "^TestReal$"},
			absent: []string{"P", "Q"},
		},
		{
			name: "line merely containing the word does not end body",
			script: `cat <<EOF
echo EOF
EOF2
 EOF
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name: "backslash outside quotes escapes the opener",
			script: `echo \<<EOF
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want: map[string]string{"P": "^TestGhost$", "Q": "^TestReal$"},
		},
		{
			name: "semicolon is a word break after the delimiter",
			script: `cat <<EOF;
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name:   "carriage returns on opener and end lines bare word",
			script: "cat <<EOF\r\nP='^TestGhost$'\nEOF\r\nQ='^TestReal$'\n",
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name:   "carriage returns on opener and end lines quoted word",
			script: "cat <<'EOF'\r\nP='^TestGhost$'\nEOF\r\nQ='^TestReal$'\n",
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name:   "carriage returns on every line",
			script: "cat <<EOF\r\nP='^TestGhost$'\r\nEOF\r\nQ='^TestReal$'\r\n",
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name: "plain here-string does not open a heredoc",
			script: `cat <<<EOF
P='^TestGhost$'
`,
			want: map[string]string{"P": "^TestGhost$"},
		},
		{
			name: "never-closed opener restores later assignments",
			script: `cat <<EOF
P='^TestGhost$'
Q='^TestReal$'
`,
			want: map[string]string{"P": "^TestGhost$", "Q": "^TestReal$"},
		},
		{
			name: "shift inside multi-line single-quoted argument restores",
			script: `python3 -c '
print(1 << 2)
'
P='^TestGhost$'
`,
			want: map[string]string{"P": "^TestGhost$"},
		},
		{
			name: "old-style arithmetic expansion restores",
			script: `echo $[1<<2]
P='^TestGhost$'
`,
			want: map[string]string{"P": "^TestGhost$"},
		},
		{
			name: "closed heredoc before unclosed opener stays stripped",
			script: `cat <<A
P='^TestGhost$'
A
cat <<B
Q='^TestSecond$'
R='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestSecond$", "R": "^TestReal$"},
			absent: []string{"P"},
		},
		{
			name: "misdetected opener before genuine heredoc still strips genuine body",
			script: `python3 -c '
print(1 << 2)
'
cat <<'EOF'
P='^TestGhost$'
EOF
Q='^TestReal$'
`,
			want:   map[string]string{"Q": "^TestReal$"},
			absent: []string{"P"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sv := extractScriptVars(tc.script)
			for name, want := range tc.want {
				if sv.byName[name] != want {
					t.Fatalf("byName[%s] = %q, want %q (all = %v)", name, sv.byName[name], want, sv.byName)
				}
			}
			for _, name := range tc.absent {
				if v, ok := sv.byName[name]; ok {
					t.Fatalf("byName[%s] = %q, want absent (heredoc body must be skipped or restored as noted)", name, v)
				}
			}
		})
	}
}

// MINOR 1: a -run reference inside a quoted heredoc body resolves
// variables only from assignments inside that same body, in order,
// never from the outer script and never through the sole-block
// fallback. A reference inside an unquoted body resolves from the
// outer script's assignments made before the heredoc, because the
// outer shell expands it when writing the body. MINOR 3: a heredoc
// opener that never closes (including the misdetected python3 -c '...'
// shift and $[1<<2]) is restored, so a later stale name is found.
func TestAuditWorkflowHeredocRunResolution(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name: "quoted body real assignment overrides outer ghost",
			script: `P='^TestGhost$'
cat > x.sh <<'EOF'
P='^TestReal$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "quoted body export real assignment overrides outer export ghost",
			script: `export P='^TestGhost$'
cat > x.sh <<'EOF'
export P='^TestReal$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "quoted body ghost assignment is found",
			script: `cat > x.sh <<'EOF'
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "quoted body real assignment is checked clean",
			script: `cat > x.sh <<'EOF'
P='^TestReal$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "quoted body ghost overrides outer real",
			script: `P='^TestReal$'
cat > x.sh <<'EOF'
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "quoted body without assignment does not use outer ghost",
			script: `P='^TestGhost$'
cat > x.sh <<'EOF'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "quoted body assignment after the reference does not resolve it",
			script: `cat > x.sh <<'EOF'
go test . -run "$P" -count=1
P='^TestGhost$'
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "quoted body later assignment before reference wins real",
			script: `cat > x.sh <<'EOF'
P='^TestGhost$'
P='^TestReal$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "quoted body later assignment before reference wins ghost",
			script: `cat > x.sh <<'EOF'
P='^TestReal$'
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "double-quoted delimiter body ghost is found",
			script: `cat > x.sh <<"EOF"
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "backslash delimiter body ghost is found",
			script: `cat > x.sh <<\EOF
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "dash single-quoted delimiter body ghost is found",
			script: `cat > x.sh <<-'EOF'
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "quoted-parts delimiter body ghost is found",
			script: `cat > x.sh <<E"O"F
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "literal pattern inside quoted body is checked",
			script: `cat > x.sh <<'EOF'
go test . -run '^TestGhost$' -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "unquoted body resolves outer ghost assigned before heredoc",
			script: `P='^TestGhost$'
bash <<EOF
go test . -run "$P" -count=1
EOF
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "unquoted body resolves outer real assigned before heredoc",
			script: `P='^TestReal$'
bash <<EOF
go test . -run "$P" -count=1
EOF
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "unquoted body assignment is not used",
			script: `bash <<EOF
P='^TestGhost$'
go test . -run "$P" -count=1
EOF
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "unquoted body does not use assignment after heredoc",
			script: `bash <<EOF
go test . -run "$P" -count=1
EOF
P='^TestGhost$'
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "shift inside multi-line single-quoted argument restores stale name",
			script: `python3 -c '
print(1 << 2)
'
P='^TestGhost$'
go test . -run "$P" -count=1
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "old-style arithmetic expansion restores stale name",
			script: `echo $[1<<2]
P='^TestGhost$'
go test . -run "$P" -count=1
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "never-closed opener restores stale name after it",
			script: `cat <<EOF
P='^TestGhost$'
go test . -run "$P" -count=1
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "let shift never closes restores stale name after it",
			script: `let x=1<<2
P='^TestGhost$'
go test . -run "$P" -count=1
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "quoted-parts delimiter ends body and later ghost is found",
			script: `cat <<E"O"F
P='^TestReal$'
EOF
Q='^TestGhost$'
go test . -run "$Q" -count=1
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "two quoted heredocs on one line resolve each body separately",
			script: `cat > a.sh <<'A'; cat > b.sh <<'B'
P='^TestGhost$'
go test . -run "$P" -count=1
A
Q='^TestReal$'
go test . -run "$Q" -count=1
B
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 2,
		},
		{
			name: "unquoted body after earlier closed heredoc uses assignment between them",
			script: `cat > a.sh <<'A'
X='^TestReal$'
A
Q='^TestGhost$'
bash <<EOF
go test . -run "$Q" -count=1
EOF
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "X01 exported outer ghost resolves in quoted body fed to child bash",
			script: `export P='^TestGhost$'
bash <<'EOF'
go test . -run "$P" -count=1
EOF
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "X01b exported outer real resolves in quoted body fed to child bash",
			script: `export P='^TestReal$'
bash <<'EOF'
go test . -run "$P" -count=1
EOF
`,
			wantNames:   nil,
			wantChecked: 1,
		},
		{
			name: "X01c non-exported outer ghost does not resolve in quoted body",
			script: `P='^TestGhost$'
bash <<'EOF'
go test . -run "$P" -count=1
EOF
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "quoted body uses outer value exported by bare export after plain assignment",
			script: `P='^TestGhost$'
export P
bash <<'EOF'
go test . -run "$P" -count=1
EOF
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "quoted body does not use outer value exported after the heredoc",
			script: `bash <<'EOF'
go test . -run "$P" -count=1
EOF
export P='^TestGhost$'
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		{
			name: "X06 quoted body own block reports ghost",
			script: `cat > x.sh <<'EOF'
tests='
TestGhost
TestReal
'
pattern="^($(echo $tests | tr ' ' '|'))$"
go test . -run "$pattern" -count=1
EOF
bash x.sh
`,
			wantNames:   []string{"TestGhost"},
			wantChecked: 1,
		},
		{
			name: "X13 misdetected opener before real heredoc on same line reports nothing",
			script: `echo $[1<<2]; cat > x.sh <<'EOF'
export P='^TestGhost$'
EOF
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Q1 pins single-quote tracking: a << inside single quotes opens no heredoc.
		{
			name: "Q1 single-quoted << before real heredoc on same line reports nothing",
			script: `echo 'a <<X b'; cat > x.sh <<'EOF'
P='^TestGhost$'
EOF
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Q2 pins double-quote tracking: a << inside double quotes opens no heredoc.
		{
			name: "Q2 double-quoted << before real heredoc on same line reports nothing",
			script: `echo "a <<X b"; cat > x.sh <<'EOF'
P='^TestGhost$'
EOF
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Q3 pins backslash escape inside double quotes: \" does not end the quoted region before <<X.
		{
			name: "Q3 escaped quote in double quotes before real heredoc on same line reports nothing",
			script: `echo "q\" <<X"; cat > x.sh <<'EOF'
P='^TestGhost$'
EOF
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Q4 pins the (( arithmetic skip: $((1<<2)) opens no heredoc.
		{
			name: "Q4 arithmetic shift before real heredoc on same line reports nothing",
			script: `echo $((1<<2)); cat > x.sh <<'EOF'
P='^TestGhost$'
EOF
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Q5 pins escapes in a double-quoted delimiter: <<"E\"F" ends at the line E"F.
		{
			name: "Q5 double-quoted delimiter with escaped quote reports nothing",
			script: `cat > x.sh <<"E\"F"
P='^TestGhost$'
E"F
go test . -run "$P" -count=1
`,
			wantNames:   nil,
			wantChecked: 0,
		},
		// Extra pins where the second body on a line starts: after the first body closes, not on the next line.
		{
			name: "second heredoc body on one line does not use first body's variable",
			script: `cat <<'A' > a.txt; cat <<'B' > b.sh
P='^TestGhost$'
A
go test . -run "$P" -count=1
B
`,
			wantNames:   nil,
			wantChecked: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script := strings.TrimSuffix(tc.script, "\n")
			indented := strings.ReplaceAll(script, "\n", "\n          ")
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + indented + "\n")
			defined := map[string]bool{"TestReal": true}
			sortedNames := []string{"TestReal"}
			findings, checked, err := auditWorkflowFile("fake.yml", data, defined, sortedNames)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				gotNames = append(gotNames, f.Name)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

// MINOR 1 through the sole-block fallback: a reference inside a quoted
// heredoc body never falls back to the step's sole multi-line block, so
// it resolves only from the body's own assignment (H10d); a quoted-body
// reference whose variable the body never assigns is skipped, not
// checked against the sole block in the heredoc command's package.
func TestAuditWorkflowHeredocSoleBlockFallback(t *testing.T) {
	byPackage := map[string]map[string]bool{
		".":   {"TestReal": true, "TestReal2": true},
		"pkg": {"TestOther": true},
	}
	defined := map[string]bool{"TestReal": true, "TestReal2": true, "TestOther": true}
	sorted := []string{"TestOther", "TestReal", "TestReal2"}
	cases := []struct {
		name        string
		script      string
		wantNames   []string
		wantChecked int
	}{
		{
			name: "quoted body assignment resolves instead of sole-block fallback",
			script: `tests='
TestReal
TestReal2
'
pattern="^($(echo $tests | tr ' ' '|'))$"
go test . -run "$pattern" -count=1
cat > x.sh <<'EOF'
P='^TestOther$'
go test ./pkg -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 2,
		},
		{
			name: "quoted body without assignment skips instead of sole-block fallback",
			script: `tests='
TestReal
TestReal2
'
cat > x.sh <<'EOF'
go test ./pkg -run "$P" -count=1
EOF
bash x.sh
`,
			wantNames:   nil,
			wantChecked: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script := strings.TrimSuffix(tc.script, "\n")
			indented := strings.ReplaceAll(script, "\n", "\n          ")
			data := []byte("jobs:\n  example_job:\n    steps:\n      - name: run tests\n        run: |\n          " + indented + "\n")
			findings, checked, err := auditWorkflowFileByPackage("fake.yml", data, defined, sorted, byPackage)
			if err != nil {
				t.Fatal(err)
			}
			if checked != tc.wantChecked {
				t.Fatalf("checked = %d, want %d (findings = %+v)", checked, tc.wantChecked, findings)
			}
			var gotNames []string
			for _, f := range findings {
				got := f.Name
				if f.Package != "" {
					got += "@" + f.Package
				}
				gotNames = append(gotNames, got)
			}
			if len(gotNames) != len(tc.wantNames) {
				t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
			}
			for i := range tc.wantNames {
				if gotNames[i] != tc.wantNames[i] {
					t.Fatalf("findings = %+v, want names %q", findings, tc.wantNames)
				}
			}
		})
	}
}

func staleAuditRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	start := dir
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod found walking up from %s", start)
		}
		dir = parent
	}
}

// The audit over this repository's real workflow files must stay clean,
// so the checker cannot break its own CI gate again.
func TestAuditWorkflowRealWorkflowsHaveNoStaleRunNames(t *testing.T) {
	repoRoot := staleAuditRepoRoot(t)
	workflowGlob := filepath.Join(repoRoot, ".github", "workflows", "*.yml")
	paths, err := filepath.Glob(workflowGlob)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no workflow files matched %q", workflowGlob)
	}
	var out bytes.Buffer
	if err := runStaleRunNamesCheck(workflowGlob, repoRoot, &out); err != nil {
		t.Fatalf("stale-run audit over the real workflows failed: %v\n%s", err, out.String())
	}
	// The floor is deliberately a little below today's count (34-35
	// checked patterns) and must only be lowered with a reason recorded
	// here: lowering it to make a coverage loss pass would defeat the
	// point, which is that losing most coverage -- or comparing
	// nothing at all -- fails this gate instead of passing silently.
	const minCheckedPatterns = 30
	fields := strings.Fields(out.String())
	if len(fields) < 2 || fields[0] != "Checked" {
		t.Fatalf("output = %q, want it to start with the checked-pattern count", out.String())
	}
	checked, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("output = %q: checked count is not a number: %v", out.String(), err)
	}
	t.Logf("checked %d -run/--run pattern(s) across the real workflows", checked)
	if checked < minCheckedPatterns {
		t.Fatalf("checked %d -run/--run pattern(s) across the real workflows, want at least %d (see the floor comment above)", checked, minCheckedPatterns)
	}
}
