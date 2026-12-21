package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const losAngelesZone = "America/Los_Angeles"

var (
	releaseVersionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.([1-9][0-9]*))?$`)
	shaPattern            = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// ci.yml names each run "ci [tier: light|heavy] ...". A release needs the
	// heavy tier: the light tier, which pull requests run, skips the race,
	// cgo, timing and wasm gates.
	ciRunNameTierPattern = regexp.MustCompile(`^ci \[tier: (light|heavy)\] `)
)

type releaseVersion struct {
	major int
	minor int
	patch int
	rc    int
}

type validationInput struct {
	Version             string
	CandidateSHA        string
	ReleaseKind         string
	ReceiptURI          string
	Incident            string
	WhyWaitingIsWorse   string
	LatestTag           string
	LatestRCTag         string
	CIRunID             string
	CIRunURL            string
	CIRunName           string
	CIEvent             string
	CISHA               string
	CIConclusion        string
	CICompletedAt       string
	MainExactCandidate  bool
	TagAbsent           bool
	TagMatchesCandidate bool
	ReleaseAbsent       bool
	RepositoryRoot      string
	Now                 time.Time
}

type releasePolicyFacts struct {
	Kind                  string `json:"kind"`
	Prerelease            bool   `json:"prerelease"`
	VersionIncrement      string `json:"version_increment"`
	LosAngelesThursday    bool   `json:"los_angeles_thursday"`
	SoakSeconds           int64  `json:"soak_seconds"`
	IncidentPresent       bool   `json:"incident_present"`
	DelayRationalePresent bool   `json:"delay_rationale_present"`
}

type evidencePolicyFacts struct {
	MainExactCandidate      bool `json:"main_exact_candidate"`
	CIExactCandidate        bool `json:"ci_exact_candidate"`
	CIFullDispatch          bool `json:"ci_full_dispatch"`
	CIHeavyTier             bool `json:"ci_heavy_tier"`
	CISuccessful            bool `json:"ci_successful"`
	CICompletionNotFuture   bool `json:"ci_completion_not_future"`
	TagAbsent               bool `json:"tag_absent"`
	TagMatchesCandidate     bool `json:"tag_matches_candidate"`
	ReleaseAbsent           bool `json:"release_absent"`
	ReceiptValid            bool `json:"receipt_valid"`
	ChangelogSectionPresent bool `json:"changelog_section_present"`
	ChangelogNotesPresent   bool `json:"changelog_notes_present"`
	ChangelogDateMatches    bool `json:"changelog_date_matches"`
	ReadmeMatches           bool `json:"readme_matches"`
	UnreleasedLinkMatches   bool `json:"unreleased_link_matches"`
	VersionLinkMatches      bool `json:"version_link_matches"`
}

type policyFacts struct {
	Release  releasePolicyFacts  `json:"release"`
	Evidence evidencePolicyFacts `json:"evidence"`
}

type ciRunEvidence struct {
	RunID       string `json:"run_id"`
	URL         string `json:"url"`
	RunName     string `json:"run_name"`
	Tier        string `json:"tier"`
	Event       string `json:"event"`
	SHA         string `json:"sha"`
	Conclusion  string `json:"conclusion"`
	CompletedAt string `json:"completed_at"`
}

type validationResult struct {
	Title       string
	Notes       string
	Summary     string
	PolicyFacts policyFacts
	CIRun       ciRunEvidence
	Receipt     receiptEvidence
}

func main() {
	var input validationInput
	var outputDirectory string
	var signReceipt bool
	var signer string
	var keyFile string
	var signOutputPath string

	flag.StringVar(&input.Version, "version", "", "release version")
	flag.StringVar(&input.CandidateSHA, "candidate-sha", "", "release candidate commit")
	flag.StringVar(&input.ReleaseKind, "release-kind", "", "release route")
	flag.StringVar(&input.ReceiptURI, "receipt-uri", "", "Hyphae release receipt")
	flag.StringVar(&input.Incident, "incident", "", "urgent patch incident")
	flag.StringVar(&input.WhyWaitingIsWorse, "why-waiting-is-worse", "", "urgent patch delay rationale")
	flag.StringVar(&input.LatestTag, "latest-tag", "", "latest stable tag")
	flag.StringVar(&input.LatestRCTag, "latest-rc-tag", "", "latest release-candidate tag for the same major.minor.patch base")
	flag.StringVar(&input.CIRunID, "ci-run-id", "", "hosted check run identifier")
	flag.StringVar(&input.CIRunURL, "ci-run-url", "", "hosted check run URL")
	flag.StringVar(&input.CIRunName, "ci-run-name", "", "hosted check run name, which carries the CI tier")
	flag.StringVar(&input.CIEvent, "ci-event", "", "hosted check run event")
	flag.StringVar(&input.CISHA, "ci-sha", "", "hosted check commit")
	flag.StringVar(&input.CIConclusion, "ci-conclusion", "", "hosted check conclusion")
	flag.StringVar(&input.CICompletedAt, "ci-completed-at", "", "hosted check completion time")
	flag.BoolVar(&input.MainExactCandidate, "main-exact-candidate", false, "current main matches the candidate")
	flag.BoolVar(&input.TagAbsent, "tag-absent", false, "remote tag is absent")
	flag.BoolVar(&input.TagMatchesCandidate, "tag-matches-candidate", false, "existing remote annotated tag peels to the candidate commit")
	flag.BoolVar(&input.ReleaseAbsent, "release-absent", false, "GitHub release is absent")
	flag.StringVar(&input.RepositoryRoot, "repository-root", ".", "repository root")
	flag.StringVar(&outputDirectory, "output-directory", "", "artifact output directory")
	flag.BoolVar(&signReceipt, "sign-receipt", false, "sign a release receipt JSON locally using a Hyphae .key sidecar and exit")
	flag.StringVar(&signer, "signer", "identity://m31labs/odvcencio", "Hyphae identity URI used with -sign-receipt")
	flag.StringVar(&keyFile, "key-file", "", "path to 0600 Hyphae Ed25519 private key sidecar used with -sign-receipt")
	flag.StringVar(&signOutputPath, "out", "", "output JSON path used with -sign-receipt (defaults to receipt asset filename)")
	flag.Parse()

	if signReceipt {
		if err := runSignReceipt(input.ReceiptURI, input.Version, input.CandidateSHA, signer, keyFile, signOutputPath); err != nil {
			fmt.Fprintf(os.Stderr, "sign receipt failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	input.Now = time.Now()
	result, err := collectReleaseEvidence(input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release evidence failed: %v\n", err)
		os.Exit(1)
	}
	if strings.TrimSpace(outputDirectory) == "" {
		fmt.Fprintln(os.Stderr, "release evidence failed: output directory is required")
		os.Exit(1)
	}
	if err := writeResult(outputDirectory, result); err != nil {
		fmt.Fprintf(os.Stderr, "release evidence failed: %v\n", err)
		os.Exit(1)
	}
	if !result.Receipt.Valid && result.Receipt.Reason != "" {
		fmt.Fprintf(os.Stderr, "release receipt rejected: %s\n", result.Receipt.Reason)
	}
}

func runSignReceipt(receiptID, version, candidateSHA, signer, keyFile, outPath string) error {
	receiptID = strings.TrimSpace(receiptID)
	signer = strings.TrimSpace(signer)
	if !validReceiptIDFormat(receiptID) {
		return fmt.Errorf("invalid receipt ID %q", receiptID)
	}
	if _, err := parseReleaseVersion(version); err != nil {
		return err
	}
	if !shaPattern.MatchString(candidateSHA) {
		return errors.New("candidate commit must contain 40 lowercase hexadecimal characters")
	}
	encodedPub, ok := productionAuthorizedSignerKeys[signer]
	if !ok {
		return fmt.Errorf("signer %q is not in productionAuthorizedSignerKeys", signer)
	}
	expectedPub, err := parseEd25519PublicKey(encodedPub)
	if err != nil {
		return fmt.Errorf("parse pinned public key for %q: %w", signer, err)
	}
	if strings.TrimSpace(keyFile) == "" {
		return errors.New("-key-file is required with -sign-receipt")
	}
	priv, err := loadHyphaePrivateKey(keyFile)
	if err != nil {
		return err
	}
	derivedPub := priv.Public().(ed25519.PublicKey)
	if !derivedPub.Equal(expectedPub) {
		return fmt.Errorf("private key public half does not match pinned key for %q", signer)
	}
	signed, err := signReleaseReceipt(signedReleaseReceipt{
		ID:           receiptID,
		Signer:       signer,
		Project:      releaseReceiptProject,
		Version:      version,
		CandidateSHA: candidateSHA,
		IssuedAt:     time.Now().UTC().Format(time.RFC3339),
	}, priv)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		return fmt.Errorf("encode signed receipt: %w", err)
	}
	encoded = append(encoded, '\n')
	if _, err := verifySignedReleaseReceipt(encoded, map[string]ed25519.PublicKey{signer: expectedPub}); err != nil {
		return fmt.Errorf("self-verify signed receipt: %w", err)
	}
	if strings.TrimSpace(outPath) == "" {
		outPath = receiptAssetFilename(receiptID)
	}
	if err := os.WriteFile(outPath, encoded, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	return nil
}

func collectReleaseEvidence(input validationInput) (validationResult, error) {
	return collectReleaseEvidenceWithVerifier(input, productionReceiptVerifier(), productionAuthorizedReceiptSigners())
}

func collectReleaseEvidenceWithVerifier(input validationInput, verifier receiptVerifier, authorizedSigners []string) (validationResult, error) {
	version, err := parseReleaseVersion(input.Version)
	if err != nil {
		return validationResult{}, err
	}
	latest, err := parseReleaseVersion(input.LatestTag)
	if err != nil {
		return validationResult{}, fmt.Errorf("latest stable tag: %w", err)
	}
	if latest.rc != 0 {
		return validationResult{}, fmt.Errorf("latest stable tag %q must not be a prerelease", input.LatestTag)
	}
	var latestRC releaseVersion
	hasLatestRC := false
	if strings.TrimSpace(input.LatestRCTag) != "" {
		parsedRC, err := parseReleaseVersion(input.LatestRCTag)
		if err != nil {
			return validationResult{}, fmt.Errorf("latest rc tag: %w", err)
		}
		if parsedRC.rc < 1 {
			return validationResult{}, fmt.Errorf("latest rc tag %q must use vX.Y.Z-rc.N", input.LatestRCTag)
		}
		latestRC = parsedRC
		hasLatestRC = true
	}
	if !shaPattern.MatchString(input.CandidateSHA) {
		return validationResult{}, errors.New("candidate commit must contain 40 lowercase hexadecimal characters")
	}

	location, err := time.LoadLocation(losAngelesZone)
	if err != nil {
		return validationResult{}, fmt.Errorf("load release time zone: %w", err)
	}
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	localNow := now.In(location)

	completedAt, completionErr := time.Parse(time.RFC3339, input.CICompletedAt)
	actualSoak := time.Duration(0)
	if completionErr == nil {
		actualSoak = now.Sub(completedAt)
	}

	changelog, err := os.ReadFile(filepath.Join(input.RepositoryRoot, "CHANGELOG.md"))
	if err != nil {
		return validationResult{}, fmt.Errorf("read changelog: %w", err)
	}
	readme, err := os.ReadFile(filepath.Join(input.RepositoryRoot, "README.md"))
	if err != nil {
		return validationResult{}, fmt.Errorf("read README: %w", err)
	}

	isPrerelease := version.rc > 0
	compareBase := input.LatestTag
	if version.rc >= 2 && hasLatestRC {
		compareBase = input.LatestRCTag
	}
	notes, date, sectionPresent, notesPresent := extractVersionNotes(string(changelog), input.Version)
	unreleasedLink := "[Unreleased]: https://github.com/odvcencio/gotreesitter/compare/" + input.Version + "...HEAD"
	versionLink := "[" + strings.TrimPrefix(input.Version, "v") + "]: https://github.com/odvcencio/gotreesitter/compare/" +
		compareBase + "..." + input.Version
	readmeText := string(readme)
	readmeMatches := strings.Contains(readmeText, "The current release is **"+input.Version+"**.")
	if isPrerelease {
		readmeMatches = strings.Contains(readmeText, "The current prerelease is **"+input.Version+"**.") &&
			strings.Contains(readmeText, "The current release is **"+input.LatestTag+"**.")
	}
	receiptID := strings.TrimSpace(input.ReceiptURI)

	expectation := receiptExpectation{
		ID:           receiptID,
		Project:      releaseReceiptProject,
		Version:      input.Version,
		CandidateSHA: input.CandidateSHA,
	}
	verification, err := verifyReceipt(verifier, authorizedSigners, expectation)
	if err != nil {
		return validationResult{}, fmt.Errorf("verify release receipt: %w", err)
	}
	receipt := receiptEvidence{
		ExpectedID:           receiptID,
		ExpectedProject:      releaseReceiptProject,
		ExpectedVersion:      input.Version,
		ExpectedCandidateSHA: input.CandidateSHA,
		Valid:                verification.Valid,
		Reason:               verification.Reason,
	}
	if verification.Valid {
		receipt.Signer = verification.Authenticated.Signer
	}
	facts := policyFacts{
		Release: releasePolicyFacts{
			Kind:                  input.ReleaseKind,
			Prerelease:            isPrerelease,
			VersionIncrement:      classifyVersionIncrement(version, latest, latestRC, hasLatestRC),
			LosAngelesThursday:    localNow.Weekday() == time.Thursday,
			SoakSeconds:           int64(actualSoak / time.Second),
			IncidentPresent:       strings.TrimSpace(input.Incident) != "",
			DelayRationalePresent: strings.TrimSpace(input.WhyWaitingIsWorse) != "",
		},
		Evidence: evidencePolicyFacts{
			MainExactCandidate:      input.MainExactCandidate,
			CIExactCandidate:        input.CISHA == input.CandidateSHA,
			CIFullDispatch:          input.CIEvent == "workflow_dispatch",
			CIHeavyTier:             ciRunTier(input.CIRunName) == "heavy",
			CISuccessful:            input.CIConclusion == "success",
			CICompletionNotFuture:   completionErr == nil && !now.Before(completedAt),
			TagAbsent:               input.TagAbsent,
			TagMatchesCandidate:     input.TagMatchesCandidate && !input.TagAbsent,
			ReleaseAbsent:           input.ReleaseAbsent,
			ReceiptValid:            verification.Valid,
			ChangelogSectionPresent: sectionPresent,
			ChangelogNotesPresent:   notesPresent,
			ChangelogDateMatches:    sectionPresent && date == localNow.Format("2006-01-02"),
			ReadmeMatches:           readmeMatches,
			UnreleasedLinkMatches:   containsLine(string(changelog), unreleasedLink),
			VersionLinkMatches:      containsLine(string(changelog), versionLink),
		},
	}

	return validationResult{
		Title:       "gotreesitter " + input.Version,
		Notes:       notes,
		Summary:     buildSummary(input, localNow, completedAt, completionErr == nil, actualSoak, facts, receipt),
		PolicyFacts: facts,
		CIRun: ciRunEvidence{
			RunID:       input.CIRunID,
			URL:         input.CIRunURL,
			RunName:     input.CIRunName,
			Tier:        ciRunTier(input.CIRunName),
			Event:       input.CIEvent,
			SHA:         input.CISHA,
			Conclusion:  input.CIConclusion,
			CompletedAt: input.CICompletedAt,
		},
		Receipt: receipt,
	}, nil
}

// ciRunTier returns the tier that a ci.yml run name states, or "" when the
// name states none.
func ciRunTier(runName string) string {
	match := ciRunNameTierPattern.FindStringSubmatch(runName)
	if match == nil {
		return ""
	}
	return match[1]
}

func classifyVersionIncrement(version, latestStable, latestRC releaseVersion, hasLatestRC bool) string {
	if version.rc == 0 {
		if version.major == latestStable.major && version.minor == latestStable.minor+1 && version.patch == 0 {
			return "next-minor"
		}
		if version.major == latestStable.major && version.minor == latestStable.minor && version.patch == latestStable.patch+1 {
			return "next-patch"
		}
		if version.major == latestStable.major+1 && version.minor == 0 && version.patch == 0 {
			return "next-major"
		}
		return "other"
	}
	if version.rc == 1 && !hasLatestRC && version.major == latestStable.major+1 && version.minor == 0 && version.patch == 0 {
		return "next-major-rc1"
	}
	if version.rc >= 2 && hasLatestRC &&
		version.major == latestStable.major+1 &&
		version.minor == 0 &&
		version.patch == 0 &&
		version.major == latestRC.major &&
		version.minor == latestRC.minor &&
		version.patch == latestRC.patch &&
		version.rc == latestRC.rc+1 {
		return "next-rc"
	}
	return "other"
}

func parseReleaseVersion(value string) (releaseVersion, error) {
	match := releaseVersionPattern.FindStringSubmatch(value)
	if match == nil {
		return releaseVersion{}, fmt.Errorf("version %q must use vX.Y.Z or vX.Y.Z-rc.N", value)
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return releaseVersion{}, fmt.Errorf("parse version %q: %w", value, err)
	}
	minor, err := strconv.Atoi(match[2])
	if err != nil {
		return releaseVersion{}, fmt.Errorf("parse version %q: %w", value, err)
	}
	patch, err := strconv.Atoi(match[3])
	if err != nil {
		return releaseVersion{}, fmt.Errorf("parse version %q: %w", value, err)
	}
	var rc int
	if match[4] != "" {
		rc, err = strconv.Atoi(match[4])
		if err != nil {
			return releaseVersion{}, fmt.Errorf("parse version %q: %w", value, err)
		}
	}
	return releaseVersion{
		major: major,
		minor: minor,
		patch: patch,
		rc:    rc,
	}, nil
}

func extractVersionNotes(changelog, version string) (notes, date string, sectionPresent, notesPresent bool) {
	number := strings.TrimPrefix(version, "v")
	header := regexp.MustCompile(`(?m)^## \[` + regexp.QuoteMeta(number) + `\] - ([0-9]{4}-[0-9]{2}-[0-9]{2})[ \t]*$`)
	match := header.FindStringSubmatchIndex(changelog)
	if match == nil {
		return "", "", false, false
	}
	notesStart := match[1]
	notesEnd := len(changelog)
	if next := strings.Index(changelog[notesStart:], "\n## "); next >= 0 {
		notesEnd = notesStart + next
	}
	notes = strings.TrimSpace(changelog[notesStart:notesEnd])
	if notes != "" {
		notes += "\n"
	}
	date = changelog[match[2]:match[3]]
	return notes, date, true, notes != ""
}

func containsLine(text, expected string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == expected {
			return true
		}
	}
	return false
}

// summaryField renders dispatch-controlled text safe for the Markdown
// job summary: CR/LF and other control runes become spaces so the
// value cannot inject new summary lines, and backticks are stripped so
// it cannot break out of its code span. Callers render the result
// inside a code span, so Markdown links, images and HTML in the
// text stay inert.
func summaryField(value string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(value) {
		switch {
		case r == '`':
			// Strip backticks.
		case r == '\r' || r == '\n' || r < 0x20 || r == 0x7f:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildSummary(
	input validationInput,
	localNow time.Time,
	completedAt time.Time,
	completionValid bool,
	actualSoak time.Duration,
	facts policyFacts,
	receipt receiptEvidence,
) string {
	var summary strings.Builder
	fmt.Fprintln(&summary, "# Release evidence summary")
	fmt.Fprintln(&summary)
	fmt.Fprintf(&summary, "- Version: `%s`\n", input.Version)
	fmt.Fprintf(&summary, "- Candidate commit: `%s`\n", input.CandidateSHA)
	fmt.Fprintf(&summary, "- Release route: `%s`\n", input.ReleaseKind)
	fmt.Fprintf(&summary, "- Prerelease: `%t`\n", facts.Release.Prerelease)
	fmt.Fprintf(&summary, "- Version increment: `%s`\n", facts.Release.VersionIncrement)
	fmt.Fprintf(&summary, "- Release receipt: `%s`\n", summaryField(input.ReceiptURI))
	if facts.Evidence.ReceiptValid {
		fmt.Fprintf(&summary, "- Verified release receipt: `%s`\n", summaryField(input.ReceiptURI))
		fmt.Fprintf(&summary, "- Verified receipt project: `%s`\n", releaseReceiptProject)
		fmt.Fprintf(&summary, "- Verified receipt version: `%s`\n", input.Version)
		fmt.Fprintf(&summary, "- Verified receipt candidate: `%s`\n", input.CandidateSHA)
	} else if receipt.Reason != "" {
		fmt.Fprintf(&summary, "- Release receipt rejection reason: `%s`\n", receipt.Reason)
	}
	fmt.Fprintf(&summary, "- Release time: `%s`\n", localNow.Format(time.RFC3339))
	fmt.Fprintf(&summary, "- Hosted CI run ID: `%s`\n", input.CIRunID)
	fmt.Fprintf(&summary, "- Hosted CI run URL: `%s`\n", input.CIRunURL)
	fmt.Fprintf(&summary, "- Hosted CI run name: `%s`\n", input.CIRunName)
	fmt.Fprintf(&summary, "- Hosted CI tier: `%s`\n", ciRunTier(input.CIRunName))
	fmt.Fprintf(&summary, "- Hosted CI event: `%s`\n", input.CIEvent)
	fmt.Fprintf(&summary, "- Hosted CI commit: `%s`\n", input.CISHA)
	fmt.Fprintf(&summary, "- Hosted CI conclusion: `%s`\n", input.CIConclusion)
	if completionValid {
		fmt.Fprintf(&summary, "- Hosted CI completion: `%s`\n", completedAt.Format(time.RFC3339))
	} else {
		fmt.Fprintln(&summary, "- Hosted CI completion: `missing`")
	}
	fmt.Fprintf(&summary, "- Soak duration: `%s`\n", actualSoak.Round(time.Second))
	fmt.Fprintln(&summary, "- Policy facts: `policy-facts.json`")
	if input.ReleaseKind == "urgent-patch" {
		incident := summaryField(input.Incident)
		if strings.TrimSpace(incident) == "" {
			incident = "missing"
		}
		fmt.Fprintf(&summary, "- Incident: `%s`\n", incident)
		delayRationale := summaryField(input.WhyWaitingIsWorse)
		if strings.TrimSpace(delayRationale) == "" {
			delayRationale = "missing"
		}
		fmt.Fprintf(&summary, "- Delay rationale: `%s`\n", delayRationale)
	}
	return summary.String()
}

func writeResult(directory string, result validationResult) error {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	policyJSON, err := json.MarshalIndent(result.PolicyFacts, "", "  ")
	if err != nil {
		return fmt.Errorf("encode policy facts: %w", err)
	}
	ciRunJSON, err := json.MarshalIndent(result.CIRun, "", "  ")
	if err != nil {
		return fmt.Errorf("encode CI run evidence: %w", err)
	}
	receiptJSON, err := json.MarshalIndent(result.Receipt, "", "  ")
	if err != nil {
		return fmt.Errorf("encode receipt evidence: %w", err)
	}
	files := []struct {
		name    string
		content []byte
	}{
		{name: "title.txt", content: []byte(result.Title + "\n")},
		{name: "notes.md", content: []byte(result.Notes)},
		{name: "summary.md", content: []byte(result.Summary)},
		{name: "policy-facts.json", content: append(policyJSON, '\n')},
		{name: "ci-run.json", content: append(ciRunJSON, '\n')},
		{name: "receipt.json", content: append(receiptJSON, '\n')},
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(directory, file.name), file.content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", file.name, err)
		}
	}
	return nil
}
