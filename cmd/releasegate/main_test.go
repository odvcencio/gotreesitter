package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestReleaseFactsRecordLosAngelesWeekdayAcrossUTCBoundary(t *testing.T) {
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	result := collect(t, input)
	if !result.PolicyFacts.Release.LosAngelesThursday {
		t.Fatal("Los Angeles Thursday fact is false")
	}
	if result.PolicyFacts.Release.VersionIncrement != "next-minor" {
		t.Fatalf("version increment = %q", result.PolicyFacts.Release.VersionIncrement)
	}
}

func TestPlannedMinorFactsMarkOtherWeekdays(t *testing.T) {
	tests := []struct {
		name string
		now  time.Time
	}{
		{name: "Wednesday", now: time.Date(2026, 7, 30, 2, 0, 0, 0, time.UTC)},
		{name: "Friday", now: time.Date(2026, 8, 1, 2, 0, 0, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, test.now)
			writeReleaseFiles(t, input.RepositoryRoot, input.Version, localDate(t, test.now), input.LatestTag, "### Changed\n\n- Release notes.\n")
			result := collect(t, input)
			if result.PolicyFacts.Release.LosAngelesThursday {
				t.Fatal("Los Angeles Thursday fact is true")
			}
		})
	}
}

func TestUrgentPatchFactsRecordWeekday(t *testing.T) {
	input := urgentInput(t, time.Date(2026, 7, 29, 19, 0, 0, 0, time.UTC))
	result := collect(t, input)
	facts := result.PolicyFacts.Release
	if facts.LosAngelesThursday {
		t.Fatal("Los Angeles Thursday fact is true")
	}
	if facts.VersionIncrement != "next-patch" {
		t.Fatalf("version increment = %q", facts.VersionIncrement)
	}
	if !facts.IncidentPresent || !facts.DelayRationalePresent {
		t.Fatal("urgent patch exception facts are false")
	}
}

func TestUrgentPatchReasonFactsAreIndependent(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*validationInput)
		check  func(releasePolicyFacts) bool
	}{
		{
			name: "missing incident",
			mutate: func(input *validationInput) {
				input.Incident = ""
			},
			check: func(facts releasePolicyFacts) bool {
				return !facts.IncidentPresent && facts.DelayRationalePresent
			},
		},
		{
			name: "missing delay rationale",
			mutate: func(input *validationInput) {
				input.WhyWaitingIsWorse = ""
			},
			check: func(facts releasePolicyFacts) bool {
				return facts.IncidentPresent && !facts.DelayRationalePresent
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := urgentInput(t, time.Date(2026, 7, 29, 19, 0, 0, 0, time.UTC))
			test.mutate(&input)
			result := collect(t, input)
			if !test.check(result.PolicyFacts.Release) {
				t.Fatalf("unexpected exception facts: %+v", result.PolicyFacts.Release)
			}
		})
	}
}

func TestVersionIncrementFactsDoNotChooseARoute(t *testing.T) {
	t.Run("minor increment on urgent input", func(t *testing.T) {
		input := urgentInput(t, time.Date(2026, 7, 29, 19, 0, 0, 0, time.UTC))
		input.Version = "v0.48.0"
		writeReleaseFiles(t, input.RepositoryRoot, input.Version, localDate(t, input.Now), input.LatestTag, "### Changed\n\n- Release notes.\n")
		result := collect(t, input)
		if result.PolicyFacts.Release.VersionIncrement != "next-minor" {
			t.Fatalf("version increment = %q", result.PolicyFacts.Release.VersionIncrement)
		}
	})

	t.Run("patch increment on planned input", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.Version = "v0.47.1"
		writeReleaseFiles(t, input.RepositoryRoot, input.Version, localDate(t, input.Now), input.LatestTag, "### Fixed\n\n- Release notes.\n")
		result := collect(t, input)
		if result.PolicyFacts.Release.VersionIncrement != "next-patch" {
			t.Fatalf("version increment = %q", result.PolicyFacts.Release.VersionIncrement)
		}
	})
}

func TestCompletionAgeFactsPreserveBoundary(t *testing.T) {
	tests := []struct {
		name        string
		soak        time.Duration
		wantSeconds int64
	}{
		{name: "47 hours 59 minutes", soak: 47*time.Hour + 59*time.Minute, wantSeconds: 172740},
		{name: "exactly 48 hours", soak: 48 * time.Hour, wantSeconds: 172800},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
			input.CICompletedAt = input.Now.Add(-test.soak).Format(time.RFC3339)
			result := collect(t, input)
			if got := result.PolicyFacts.Release.SoakSeconds; got != test.wantSeconds {
				t.Fatalf("soak seconds = %d, want %d", got, test.wantSeconds)
			}
		})
	}
}

func TestHostedCheckFactsAreIndependent(t *testing.T) {
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	input.CIEvent = "push"
	input.CIRunName = "ci [tier: light] push main"
	input.CISHA = ""
	input.CIConclusion = "failure"
	input.CICompletedAt = input.Now.Add(time.Hour).Format(time.RFC3339)
	result := collect(t, input)
	facts := result.PolicyFacts.Evidence
	if facts.CIExactCandidate || facts.CIFullDispatch || facts.CIHeavyTier || facts.CISuccessful || facts.CICompletionNotFuture {
		t.Fatalf("unexpected hosted check facts: %+v", facts)
	}
}

func TestHostedCheckFullDispatchFactRequiresManualEvent(t *testing.T) {
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	if facts := collect(t, input).PolicyFacts.Evidence; !facts.CIFullDispatch {
		t.Fatalf("manual event facts = %+v", facts)
	}

	input.CIEvent = "push"
	if facts := collect(t, input).PolicyFacts.Evidence; facts.CIFullDispatch {
		t.Fatalf("push event facts = %+v", facts)
	}
}

// A release needs a heavy-tier run: the run name that ci.yml gives it states
// the tier. A light-tier manual run, a name without a tier, or a tier that only
// appears later in the name (a pull request title, for example) does not count.
func TestHostedCheckHeavyTierFactRequiresHeavyRunName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"ci [tier: heavy] workflow_dispatch main", true},
		{"ci [tier: light] workflow_dispatch main", false},
		{"ci", false},
		{"", false},
		{"ci [tier: heavy]", false},
		{"ci [tier: light] #12 ci [tier: heavy] spoof", false},
		{"CI [tier: heavy] workflow_dispatch main", false},
	} {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.CIRunName = tc.name
		result := collect(t, input)
		if got := result.PolicyFacts.Evidence.CIHeavyTier; got != tc.want {
			t.Errorf("run name %q: heavy tier = %t, want %t", tc.name, got, tc.want)
		}
		if tc.want && result.CIRun.Tier != "heavy" {
			t.Errorf("run name %q: evidence tier = %q", tc.name, result.CIRun.Tier)
		}
	}
}

// The release workflow selects runs by the prefix that ci.yml's run name
// starts with; the two files must agree, or no run ever qualifies.
func TestReleaseWorkflowSelectsTheCIRunNamePrefix(t *testing.T) {
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		RunName string `yaml:"run-name"`
	}
	if err := yaml.Unmarshal(ci, &workflow); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(workflow.RunName, "ci [tier: ${{ ") || !strings.Contains(workflow.RunName, "&& 'heavy' || 'light' }}] ") {
		t.Fatalf("ci.yml run-name must start with \"ci [tier: <heavy or light>] \": %q", workflow.RunName)
	}
	if got := ciRunTier("ci [tier: heavy] workflow_dispatch main"); got != "heavy" {
		t.Fatalf("validator reads tier %q", got)
	}
	release, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(release)
	if got := strings.Count(text, `startswith("ci [tier: heavy] ")`); got != 2 {
		t.Fatalf("release.yml must select heavy-tier runs in verify and in publish; found %d selections", got)
	}
	if got := strings.Count(text, `-ci-run-name "$CI_RUN_NAME"`); got != 2 {
		t.Fatalf("release.yml must pass the run name to the validator through the environment twice; found %d", got)
	}
}

func TestSummaryIncludesExactHostedRunIdentity(t *testing.T) {
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	summary := collect(t, input).Summary
	for _, expected := range []string{
		input.CIRunID,
		input.CIRunURL,
		input.CIRunName,
		"Hosted CI tier: `heavy`",
		input.CIEvent,
		input.CISHA,
		input.CIConclusion,
		input.CICompletedAt,
	} {
		if !strings.Contains(summary, expected) {
			t.Fatalf("summary does not contain %q:\n%s", expected, summary)
		}
	}
}

func TestMutableGitHubFactsReachThePolicy(t *testing.T) {
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	input.MainExactCandidate = false
	input.TagAbsent = false
	input.ReleaseAbsent = false
	result := collect(t, input)
	facts := result.PolicyFacts.Evidence
	if facts.MainExactCandidate || facts.TagAbsent || facts.ReleaseAbsent {
		t.Fatalf("unexpected mutable GitHub facts: %+v", facts)
	}
}

func TestReceiptFactRequiresASignedSporeReceiptID(t *testing.T) {
	tests := []struct {
		name    string
		receipt string
		want    bool
	}{
		{
			name:    "signed spore receipt",
			receipt: "hypha-receipt:2026-08-01:v048-release",
			want:    true,
		},
		{
			name:    "legacy Hyphae URI",
			receipt: "hypha://m31labs/gotreesitter/release/v0.48.0",
			want:    false,
		},
		{
			name:    "invalid receipt date",
			receipt: "hypha-receipt:2026-02-30:v048-release",
			want:    false,
		},
		{
			name:    "missing short ID",
			receipt: "hypha-receipt:2026-08-01:",
			want:    false,
		},
		{
			name:    "non-spore receipt",
			receipt: "hypha-receipt:graft:2026-08-01:7f3a",
			want:    false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
			input.ReceiptURI = test.receipt
			if got := collect(t, input).PolicyFacts.Evidence.ReceiptValid; got != test.want {
				t.Fatalf("receipt valid = %t, want %t", got, test.want)
			}
		})
	}
}

func TestReleaseDocumentFacts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*validationInput)
		check  func(validationResult) bool
	}{
		{
			name: "README mismatch",
			mutate: func(input *validationInput) {
				writeFile(t, filepath.Join(input.RepositoryRoot, "README.md"), "The current release is **v0.47.0**.\n")
			},
			check: func(result validationResult) bool {
				return !result.PolicyFacts.Evidence.ReadmeMatches
			},
		},
		{
			name: "missing changelog section",
			mutate: func(input *validationInput) {
				writeFile(t, filepath.Join(input.RepositoryRoot, "CHANGELOG.md"),
					"[Unreleased]: https://github.com/odvcencio/gotreesitter/compare/v0.48.0...HEAD\n")
			},
			check: func(result validationResult) bool {
				facts := result.PolicyFacts.Evidence
				return !facts.ChangelogSectionPresent && !facts.ChangelogNotesPresent && result.Notes == ""
			},
		},
		{
			name: "bad comparison base",
			mutate: func(input *validationInput) {
				path := filepath.Join(input.RepositoryRoot, "CHANGELOG.md")
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, path, strings.ReplaceAll(string(content), "compare/v0.48.0...HEAD", "compare/v0.47.0...HEAD"))
			},
			check: func(result validationResult) bool {
				return !result.PolicyFacts.Evidence.UnreleasedLinkMatches
			},
		},
		{
			name: "empty notes",
			mutate: func(input *validationInput) {
				writeReleaseFiles(t, input.RepositoryRoot, input.Version, localDate(t, input.Now), input.LatestTag, "")
			},
			check: func(result validationResult) bool {
				facts := result.PolicyFacts.Evidence
				return facts.ChangelogSectionPresent && !facts.ChangelogNotesPresent
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
			test.mutate(&input)
			result := collect(t, input)
			if !test.check(result) {
				t.Fatalf("unexpected release facts: %+v", result.PolicyFacts)
			}
		})
	}
}

func TestMalformedEvidenceStopsFactCollection(t *testing.T) {
	t.Run("invalid version", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.Version = "0.48.0"
		if _, err := collectReleaseEvidence(input); err == nil {
			t.Fatal("fact collection succeeded with an invalid version")
		}
	})

	t.Run("invalid completion time becomes deny evidence", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.CICompletedAt = "not-a-time"
		result := collect(t, input)
		if result.PolicyFacts.Evidence.CICompletionNotFuture {
			t.Fatal("invalid completion time produced valid evidence")
		}
	})
}

func TestWriteResultEmitsDeterministicPolicyFactsAndCIRun(t *testing.T) {
	directory := t.TempDir()
	input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
	result := collect(t, input)
	if err := writeResult(directory, result); err != nil {
		t.Fatalf("write result: %v", err)
	}
	for _, name := range []string{"title.txt", "notes.md", "summary.md", "policy-facts.json", "ci-run.json"} {
		content, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if len(content) == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
	content, err := os.ReadFile(filepath.Join(directory, "policy-facts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded policyFacts
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatalf("decode policy facts: %v", err)
	}
	if decoded.Release.Kind != "planned-minor" || !decoded.Evidence.CIExactCandidate || !decoded.Evidence.CIFullDispatch || !decoded.Evidence.CIHeavyTier {
		t.Fatalf("decoded policy facts = %+v", decoded)
	}
	content, err = os.ReadFile(filepath.Join(directory, "ci-run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ciRun ciRunEvidence
	if err := json.Unmarshal(content, &ciRun); err != nil {
		t.Fatalf("decode CI run evidence: %v", err)
	}
	if ciRun != result.CIRun {
		t.Fatalf("decoded CI run evidence = %+v", ciRun)
	}
}

func TestReleaseCandidateAndMajorVersionFacts(t *testing.T) {
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)

	t.Run("v0.59.0 to v1.0.0-rc.1", func(t *testing.T) {
		input := plannedInput(t, now)
		input.Version = "v1.0.0-rc.1"
		input.LatestTag = "v0.59.0"
		input.LatestRCTag = ""
		input.ReleaseKind = "release-candidate"
		writeReleaseFilesWithReadme(t, input.RepositoryRoot, input.Version, localDate(t, now), "v0.59.0",
			"### Highlights\n\n- First v1.0.0 release candidate.\n",
			"# gotreesitter\n\nThe current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.1**.\n")

		result := collect(t, input)
		rel := result.PolicyFacts.Release
		ev := result.PolicyFacts.Evidence
		if !rel.Prerelease {
			t.Fatalf("prerelease = false, want true")
		}
		if rel.VersionIncrement != "next-major-rc1" {
			t.Fatalf("version increment = %q, want next-major-rc1", rel.VersionIncrement)
		}
		if !ev.ReadmeMatches || !ev.VersionLinkMatches || !ev.UnreleasedLinkMatches || !ev.ChangelogSectionPresent || !ev.ChangelogNotesPresent || !ev.ChangelogDateMatches {
			t.Fatalf("unexpected evidence facts: %+v", ev)
		}
	})

	t.Run("v1.0.0-rc.1 to v1.0.0-rc.2 compares against rc.1", func(t *testing.T) {
		input := plannedInput(t, now)
		input.Version = "v1.0.0-rc.2"
		input.LatestTag = "v0.59.0"
		input.LatestRCTag = "v1.0.0-rc.1"
		input.ReleaseKind = "release-candidate"
		writeReleaseFilesWithReadme(t, input.RepositoryRoot, input.Version, localDate(t, now), "v1.0.0-rc.1",
			"### Fixed\n\n- RC.2 fix.\n",
			"# gotreesitter\n\nThe current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.2**.\n")

		result := collect(t, input)
		rel := result.PolicyFacts.Release
		ev := result.PolicyFacts.Evidence
		if !rel.Prerelease {
			t.Fatalf("prerelease = false, want true")
		}
		if rel.VersionIncrement != "next-rc" {
			t.Fatalf("version increment = %q, want next-rc", rel.VersionIncrement)
		}
		if !ev.ReadmeMatches || !ev.VersionLinkMatches || !ev.UnreleasedLinkMatches {
			t.Fatalf("unexpected evidence facts: %+v", ev)
		}
	})

	t.Run("v0.59.0 to v1.0.0 GA compares against latest stable", func(t *testing.T) {
		input := plannedInput(t, now)
		input.Version = "v1.0.0"
		input.LatestTag = "v0.59.0"
		input.LatestRCTag = "v1.0.0-rc.2"
		input.ReleaseKind = "planned-major"
		writeReleaseFilesWithReadme(t, input.RepositoryRoot, input.Version, localDate(t, now), "v0.59.0",
			"### Highlights\n\n- v1.0.0 GA.\n",
			"# gotreesitter\n\nThe current release is **v1.0.0**.\n")

		result := collect(t, input)
		rel := result.PolicyFacts.Release
		ev := result.PolicyFacts.Evidence
		if rel.Prerelease {
			t.Fatalf("prerelease = true, want false")
		}
		if rel.VersionIncrement != "next-major" {
			t.Fatalf("version increment = %q, want next-major", rel.VersionIncrement)
		}
		if !ev.ReadmeMatches || !ev.VersionLinkMatches || !ev.UnreleasedLinkMatches {
			t.Fatalf("unexpected evidence facts: %+v", ev)
		}
	})

	t.Run("v1.0.0-rc.1 partial-publication recovery", func(t *testing.T) {
		input := plannedInput(t, now)
		input.Version = "v1.0.0-rc.1"
		input.LatestTag = "v0.59.0"
		input.LatestRCTag = ""
		input.ReleaseKind = "release-candidate"
		input.TagAbsent = false
		input.TagMatchesCandidate = true
		input.ReleaseAbsent = true
		writeReleaseFilesWithReadme(t, input.RepositoryRoot, input.Version, localDate(t, now), "v0.59.0",
			"### Highlights\n\n- First v1.0.0 release candidate.\n",
			"# gotreesitter\n\nThe current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.1**.\n")

		result := collect(t, input)
		rel := result.PolicyFacts.Release
		ev := result.PolicyFacts.Evidence
		if rel.VersionIncrement != "next-major-rc1" || !rel.Prerelease {
			t.Fatalf("unexpected release facts: %+v", rel)
		}
		if ev.TagAbsent || !ev.TagMatchesCandidate || !ev.ReleaseAbsent || !ev.ReadmeMatches || !ev.VersionLinkMatches {
			t.Fatalf("unexpected evidence facts: %+v", ev)
		}
	})

	t.Run("v1.0.0-rc.2 partial-publication recovery", func(t *testing.T) {
		input := plannedInput(t, now)
		input.Version = "v1.0.0-rc.2"
		input.LatestTag = "v0.59.0"
		input.LatestRCTag = "v1.0.0-rc.1"
		input.ReleaseKind = "release-candidate"
		input.TagAbsent = false
		input.TagMatchesCandidate = true
		input.ReleaseAbsent = true
		writeReleaseFilesWithReadme(t, input.RepositoryRoot, input.Version, localDate(t, now), "v1.0.0-rc.1",
			"### Fixed\n\n- RC.2 fix.\n",
			"# gotreesitter\n\nThe current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.2**.\n")

		result := collect(t, input)
		rel := result.PolicyFacts.Release
		ev := result.PolicyFacts.Evidence
		if rel.VersionIncrement != "next-rc" || !rel.Prerelease {
			t.Fatalf("unexpected release facts: %+v", rel)
		}
		if ev.TagAbsent || !ev.TagMatchesCandidate || !ev.ReleaseAbsent || !ev.ReadmeMatches || !ev.VersionLinkMatches {
			t.Fatalf("unexpected evidence facts: %+v", ev)
		}
	})
}

func TestInvalidRCVersionsAndJumps(t *testing.T) {
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)

	t.Run("parse errors", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			version     string
			latestTag   string
			latestRCTag string
		}{
			{name: "rc.0 version", version: "v1.0.0-rc.0", latestTag: "v0.59.0"},
			{name: "leading zero rc", version: "v1.0.0-rc.01", latestTag: "v0.59.0"},
			{name: "alpha prerelease", version: "v1.0.0-alpha.1", latestTag: "v0.59.0"},
			{name: "latest stable is rc", version: "v1.0.0", latestTag: "v1.0.0-rc.1"},
			{name: "latest rc is stable", version: "v1.0.0-rc.2", latestTag: "v0.59.0", latestRCTag: "v1.0.0"},
			{name: "latest rc malformed", version: "v1.0.0-rc.2", latestTag: "v0.59.0", latestRCTag: "v1.0.0-rc.0"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				input := plannedInput(t, now)
				input.Version = tc.version
				input.LatestTag = tc.latestTag
				input.LatestRCTag = tc.latestRCTag
				if _, err := collectReleaseEvidence(input); err == nil {
					t.Fatalf("expected error for %+v", tc)
				}
			})
		}
	})

	t.Run("invalid jumps classify as other", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			version     string
			latestTag   string
			latestRCTag string
		}{
			{name: "rc.2 without rc.1", version: "v1.0.0-rc.2", latestTag: "v0.59.0", latestRCTag: ""},
			{name: "rc.1 when rc.1 exists", version: "v1.0.0-rc.1", latestTag: "v0.59.0", latestRCTag: "v1.0.0-rc.1"},
			{name: "skipping rc.2 to rc.3", version: "v1.0.0-rc.3", latestTag: "v0.59.0", latestRCTag: "v1.0.0-rc.1"},
			{name: "non-zero minor on rc.1", version: "v1.1.0-rc.1", latestTag: "v0.59.0", latestRCTag: ""},
			{name: "rc base mismatch", version: "v1.0.0-rc.2", latestTag: "v0.59.0", latestRCTag: "v2.0.0-rc.1"},
			{name: "minor bump rc.1", version: "v0.60.0-rc.1", latestTag: "v0.59.0", latestRCTag: ""},
			{name: "rc.2 after major already shipped", version: "v1.0.0-rc.2", latestTag: "v1.0.0", latestRCTag: "v1.0.0-rc.1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				input := plannedInput(t, now)
				input.Version = tc.version
				input.LatestTag = tc.latestTag
				input.LatestRCTag = tc.latestRCTag
				result := collect(t, input)
				if got := result.PolicyFacts.Release.VersionIncrement; got != "other" {
					t.Fatalf("version increment = %q, want other", got)
				}
			})
		}
	})
}

func TestTagMatchesCandidateFailsClosedWhenTagAbsent(t *testing.T) {
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)

	tests := []struct {
		name                string
		tagAbsent           bool
		tagMatchesCandidate bool
		want                bool
	}{
		{name: "existing tag matches candidate", tagAbsent: false, tagMatchesCandidate: true, want: true},
		{name: "existing tag mismatches candidate", tagAbsent: false, tagMatchesCandidate: false, want: false},
		{name: "absent tag forces false", tagAbsent: true, tagMatchesCandidate: true, want: false},
		{name: "absent tag and false", tagAbsent: true, tagMatchesCandidate: false, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := plannedInput(t, now)
			input.TagAbsent = tc.tagAbsent
			input.TagMatchesCandidate = tc.tagMatchesCandidate
			got := collect(t, input).PolicyFacts.Evidence.TagMatchesCandidate
			if got != tc.want {
				t.Fatalf("tag_matches_candidate = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestReadmeMatchesDistinguishesStableAndPrerelease(t *testing.T) {
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		version string
		readme  string
		want    bool
	}{
		{
			name:    "prerelease accepts prerelease line alongside stable line",
			version: "v1.0.0-rc.1",
			readme:  "The current release is **v0.59.0**. The current prerelease is **v1.0.0-rc.1**.\n",
			want:    true,
		},
		{
			name:    "prerelease rejects missing stable line",
			version: "v1.0.0-rc.1",
			readme:  "The current prerelease is **v1.0.0-rc.1**.\n",
			want:    false,
		},
		{
			name:    "prerelease rejects wrong stable version",
			version: "v1.0.0-rc.1",
			readme:  "The current release is **v0.58.0**. The current prerelease is **v1.0.0-rc.1**.\n",
			want:    false,
		},
		{
			name:    "prerelease rejects stable release line",
			version: "v1.0.0-rc.1",
			readme:  "The current release is **v1.0.0-rc.1**.\n",
			want:    false,
		},
		{
			name:    "stable accepts stable release line",
			version: "v1.0.0",
			readme:  "The current release is **v1.0.0**.\n",
			want:    true,
		},
		{
			name:    "stable rejects prerelease line",
			version: "v1.0.0",
			readme:  "The current prerelease is **v1.0.0**.\n",
			want:    false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := plannedInput(t, now)
			input.Version = tc.version
			input.LatestTag = "v0.59.0"
			writeFile(t, filepath.Join(input.RepositoryRoot, "README.md"), tc.readme)
			if got := collect(t, input).PolicyFacts.Evidence.ReadmeMatches; got != tc.want {
				t.Fatalf("readme_matches = %t, want %t", got, tc.want)
			}
		})
	}
}

func collect(t *testing.T, input validationInput) validationResult {
	t.Helper()
	result, err := collectReleaseEvidence(input)
	if err != nil {
		t.Fatalf("collect release evidence: %v", err)
	}
	return result
}

func plannedInput(t *testing.T, now time.Time) validationInput {
	t.Helper()
	root := t.TempDir()
	input := validationInput{
		Version:            "v0.48.0",
		CandidateSHA:       strings.Repeat("a", 40),
		ReleaseKind:        "planned-minor",
		ReceiptURI:         "hypha-receipt:2026-08-01:v048-release",
		LatestTag:          "v0.47.0",
		CIRunID:            "29892922471",
		CIRunURL:           "https://github.com/odvcencio/gotreesitter/actions/runs/29892922471",
		CIRunName:          "ci [tier: heavy] workflow_dispatch main",
		CIEvent:            "workflow_dispatch",
		CISHA:              strings.Repeat("a", 40),
		CIConclusion:       "success",
		CICompletedAt:      now.Add(-48 * time.Hour).Format(time.RFC3339),
		MainExactCandidate: true,
		TagAbsent:          true,
		ReleaseAbsent:      true,
		RepositoryRoot:     root,
		Now:                now,
	}
	writeReleaseFiles(t, root, input.Version, localDate(t, now), input.LatestTag, "### Changed\n\n- Release notes.\n")
	return input
}

func urgentInput(t *testing.T, now time.Time) validationInput {
	t.Helper()
	root := t.TempDir()
	input := validationInput{
		Version:            "v0.47.1",
		CandidateSHA:       strings.Repeat("b", 40),
		ReleaseKind:        "urgent-patch",
		ReceiptURI:         "hypha-receipt:2026-07-29:v0471-patch",
		Incident:           "The parser returns a wrong tree.",
		WhyWaitingIsWorse:  "Users receive incorrect parse results.",
		LatestTag:          "v0.47.0",
		CIRunID:            "29892922471",
		CIRunURL:           "https://github.com/odvcencio/gotreesitter/actions/runs/29892922471",
		CIRunName:          "ci [tier: heavy] workflow_dispatch main",
		CIEvent:            "workflow_dispatch",
		CISHA:              strings.Repeat("b", 40),
		CIConclusion:       "success",
		CICompletedAt:      now.Add(-time.Hour).Format(time.RFC3339),
		MainExactCandidate: true,
		TagAbsent:          true,
		ReleaseAbsent:      true,
		RepositoryRoot:     root,
		Now:                now,
	}
	writeReleaseFiles(t, root, input.Version, localDate(t, now), input.LatestTag, "### Fixed\n\n- Urgent correction.\n")
	return input
}

func writeReleaseFiles(t *testing.T, root, version, date, previousTag, notes string) {
	t.Helper()
	writeReleaseFilesWithReadme(t, root, version, date, previousTag, notes,
		"# gotreesitter\n\nThe current release is **"+version+"**.\n")
}

func writeReleaseFilesWithReadme(t *testing.T, root, version, date, previousTag, notes, readme string) {
	t.Helper()
	number := strings.TrimPrefix(version, "v")
	changelog := "# Changelog\n\n## [Unreleased]\n\n" +
		"## [" + number + "] - " + date + "\n\n" + notes + "\n" +
		"## [" + strings.TrimPrefix(previousTag, "v") + "] - 2026-07-23\n\n- Previous release.\n\n" +
		"[Unreleased]: https://github.com/odvcencio/gotreesitter/compare/" + version + "...HEAD\n" +
		"[" + number + "]: https://github.com/odvcencio/gotreesitter/compare/" + previousTag + "..." + version + "\n"
	writeFile(t, filepath.Join(root, "CHANGELOG.md"), changelog)
	writeFile(t, filepath.Join(root, "README.md"), readme)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func localDate(t *testing.T, value time.Time) string {
	t.Helper()
	location, err := time.LoadLocation(losAngelesZone)
	if err != nil {
		t.Fatal(err)
	}
	return value.In(location).Format("2006-01-02")
}
