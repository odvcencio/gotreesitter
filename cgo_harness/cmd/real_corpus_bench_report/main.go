package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	benchmarkSuffixRE          = regexp.MustCompile(`-\d+$`)
	benchmarkRunRE             = regexp.MustCompile(`^BenchmarkParityRealCorpusParse(Full|IncrementalSingleByteEdit|IncrementalNoEdit)/([^/\s]+)(?:/|\s|$)`)
	benchmarkFailureRE         = regexp.MustCompile(`^--- FAIL: BenchmarkParityRealCorpusParse(Full|IncrementalSingleByteEdit|IncrementalNoEdit)/([^/\s]+)`)
	structuralParityMismatchRE = regexp.MustCompile(`structural parity mismatch before benchmark for ([^/\s:]+)/([^:\s]+):\s*(.*)$`)
	knownMismatchRE            = regexp.MustCompile(`known mismatch:\s*(.*)$`)
	gotreesitterTruncatedRE    = regexp.MustCompile(`gotreesitter full ([^/\s:]+)/([^:\s]+) truncated:\s*(.*)$`)
	noCorpusFilesRE            = regexp.MustCompile(`real corpus filters selected no files under (.*)$`)
	skippedMismatchFilesRE     = regexp.MustCompile(`GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH skipped \d+/\d+ file\(s\):\s*(.*)$`)
	noParityCleanFilesRE       = regexp.MustCompile(`GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH selected no parity-clean files; skipped=(.*)$`)
	editSiteSkipRE             = regexp.MustCompile(`\bskip\s+(.+?): no single-byte incremental edit site matched benchmark constraints$`)
	editCandidateSkipRE        = regexp.MustCompile(`\bskip\s+(.+?)\s+candidate=(.+)$`)
	noSelectedEditSitesRE      = regexp.MustCompile(`no selected files had a single-byte incremental edit site matching benchmark constraints`)
	attemptedLanguagesRE       = regexp.MustCompile(`(?:^|\s)GTS_(?:REAL_CORPUS_BENCH|PARITY_BENCH)_LANGS=([^\s]+)`)
)

type sample struct {
	Suite      string             `json:"suite"`
	Language   string             `json:"language"`
	Backend    string             `json:"backend"`
	Iterations int64              `json:"iterations"`
	Metrics    map[string]float64 `json:"metrics"`
	Source     string             `json:"source,omitempty"`
	RunDir     string             `json:"-"`
}

type metricSummary struct {
	Samples         int     `json:"samples"`
	Median          float64 `json:"median"`
	Mean            float64 `json:"mean"`
	Min             float64 `json:"min"`
	Max             float64 `json:"max"`
	StdDev          float64 `json:"stddev,omitempty"`
	RelStdDev       float64 `json:"rel_stddev,omitempty"`
	MedianAbsDev    float64 `json:"median_abs_dev,omitempty"`
	RelMedianAbsDev float64 `json:"rel_median_abs_dev,omitempty"`
}

type benchmarkSummary struct {
	Suite      string                   `json:"suite"`
	Language   string                   `json:"language"`
	Backend    string                   `json:"backend"`
	Iterations metricSummary            `json:"iterations"`
	Metrics    map[string]metricSummary `json:"metrics"`
}

type languageReport struct {
	Language               string                        `json:"language"`
	Readiness              string                        `json:"readiness,omitempty"`
	Expectation            string                        `json:"expectation,omitempty"`
	Failure                string                        `json:"failure,omitempty"`
	FailureSource          string                        `json:"failure_source,omitempty"`
	FullRatio              float64                       `json:"full_ratio,omitempty"`
	EditRatio              float64                       `json:"edit_ratio,omitempty"`
	NoEditRatio            float64                       `json:"noedit_ratio,omitempty"`
	WorstRatio             float64                       `json:"worst_ratio,omitempty"`
	FullGoNanos            float64                       `json:"full_go_ns,omitempty"`
	FullCNanos             float64                       `json:"full_c_ns,omitempty"`
	EditGoNanos            float64                       `json:"edit_go_ns,omitempty"`
	EditCNanos             float64                       `json:"edit_c_ns,omitempty"`
	NoEditGoNanos          float64                       `json:"noedit_go_ns,omitempty"`
	NoEditCNanos           float64                       `json:"noedit_c_ns,omitempty"`
	MinNSOpSamples         int                           `json:"min_ns_op_samples,omitempty"`
	MaxNSOpRelStdDev       float64                       `json:"max_ns_op_rel_stddev,omitempty"`
	MaxNSOpRelMedianAbsDev float64                       `json:"max_ns_op_rel_median_abs_dev,omitempty"`
	MaxRSSKB               int64                         `json:"max_rss_kb,omitempty"`
	OOMKilled              bool                          `json:"oom_killed,omitempty"`
	QualityNotes           []string                      `json:"quality_notes,omitempty"`
	TopAttribution         []attributionBucket           `json:"top_attribution,omitempty"`
	GoSuiteMetrics         map[string]map[string]float64 `json:"go_suite_metrics,omitempty"`
	CSuiteMetrics          map[string]map[string]float64 `json:"c_suite_metrics,omitempty"`
}

const (
	fullParseTargetRatio   = 1.0
	incrementalTargetRatio = 1.0
	logScannerMaxTokenSize = 64 * 1024 * 1024

	readinessMeetsTargets          = "meets-current-targets"
	readinessNeedsFullParseWork    = "needs-full-parse-work"
	readinessNeedsIncrementalWork  = "needs-incremental-work"
	readinessNeedsFullAndIncrWork  = "needs-full-and-incremental-work"
	readinessIncompleteMeasurement = "incomplete-measurement"
	readinessParityBlocked         = "parity-blocked"
	readinessBenchmarkRunAborted   = "benchmark-run-aborted"
	readinessCorpusUnavailable     = "corpus-unavailable"
)

type failureSummary struct {
	Language string `json:"language"`
	Kind     string `json:"kind,omitempty"`
	File     string `json:"file,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Source   string `json:"source,omitempty"`
	RunDir   string `json:"run_dir,omitempty"`
}

type attributionBucket struct {
	Suite string  `json:"suite"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type report struct {
	GeneratedAt        string             `json:"generated_at"`
	Inputs             []string           `json:"inputs"`
	Samples            int                `json:"samples"`
	Runs               []runResource      `json:"runs,omitempty"`
	AttemptedLanguages []string           `json:"attempted_languages,omitempty"`
	Failures           []failureSummary   `json:"failures,omitempty"`
	Benchmarks         []benchmarkSummary `json:"benchmarks"`
	Languages          []languageReport   `json:"languages"`
}

type runResource struct {
	SourceDir           string `json:"source_dir"`
	Language            string `json:"language,omitempty"`
	MaxRSSKB            int64  `json:"max_rss_kb,omitempty"`
	OOMKilled           *bool  `json:"oom_killed,omitempty"`
	ExitCode            *int   `json:"exit_code,omitempty"`
	Memory              string `json:"memory,omitempty"`
	GOMEMLimit          string `json:"gomemlimit,omitempty"`
	AllowMismatch       *bool  `json:"allow_mismatch,omitempty"`
	SkipMismatch        *bool  `json:"skip_mismatch,omitempty"`
	StateError          string `json:"state_error,omitempty"`
	WallTimedOut        bool   `json:"wall_timed_out,omitempty"`
	Command             string `json:"command,omitempty"`
	ExpectedRepetitions int    `json:"expected_repetitions,omitempty"`
}

type key struct {
	suite    string
	language string
	backend  string
}

func main() {
	var (
		inputsCSV string
		outJSON   string
		outMD     string
	)
	flag.StringVar(&inputsCSV, "input", "", "comma-separated benchmark log files or directories; positional args are also accepted")
	flag.StringVar(&outJSON, "out-json", "real_corpus_bench_report.json", "JSON report path")
	flag.StringVar(&outMD, "out-md", "", "optional Markdown report path")
	flag.Parse()

	inputs := parseInputList(inputsCSV)
	inputs = append(inputs, flag.Args()...)
	if len(inputs) == 0 {
		fatalf("provide at least one benchmark log via -input or positional args")
	}
	files, err := expandInputs(inputs)
	if err != nil {
		fatalf("expand inputs: %v", err)
	}
	if len(files) == 0 {
		fatalf("no benchmark log files selected")
	}

	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		fatalf("parse benchmark logs: %v", err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		fatalf("parse benchmark failures: %v", err)
	}
	attemptedLanguages, err := parseAttemptedLanguagesFiles(files)
	if err != nil {
		fatalf("parse attempted languages: %v", err)
	}
	if len(samples) == 0 && len(failures) == 0 && len(attemptedLanguages) == 0 {
		fatalf("no BenchmarkParityRealCorpusParse lines or parity failure lines found")
	}
	resources, err := parseRunResources(files)
	if err != nil {
		fatalf("parse run resources: %v", err)
	}

	r := buildReport(files, samples, resources, failures, attemptedLanguages)
	if err := writeJSON(outJSON, r); err != nil {
		fatalf("write %s: %v", outJSON, err)
	}
	if outMD != "" {
		if err := writeMarkdown(outMD, r); err != nil {
			fatalf("write %s: %v", outMD, err)
		}
	}
	fmt.Printf("wrote report json: %s\n", outJSON)
	if outMD != "" {
		fmt.Printf("wrote report markdown: %s\n", outMD)
	}
	fmt.Printf("samples: %d languages: %d\n", r.Samples, len(r.Languages))
}

func parseInputList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func expandInputs(inputs []string) ([]string, error) {
	seen := map[string]bool{}
	var files []string
	for _, input := range inputs {
		st, err := os.Stat(input)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			if !seen[input] {
				seen[input] = true
				files = append(files, input)
			}
			continue
		}
		err = filepath.WalkDir(input, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".log", ".txt", ".out":
			default:
				return nil
			}
			if !seen[path] {
				seen[path] = true
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func parseAttemptedLanguagesFiles(files []string) ([]string, error) {
	seen := map[string]bool{}
	for _, path := range files {
		fileLanguages, err := parseAttemptedLanguagesFile(path)
		if err != nil {
			return nil, err
		}
		for _, language := range fileLanguages {
			if isAggregateLanguageSelector(language) {
				continue
			}
			seen[language] = true
		}
	}
	languages := make([]string, 0, len(seen))
	for language := range seen {
		languages = append(languages, language)
	}
	sort.Strings(languages)
	return languages, nil
}

func parseAttemptedLanguagesFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	seen := map[string]bool{}
	scanner := newLogScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		for _, language := range parseAttemptedLanguagesFromLine(line) {
			seen[language] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	languages := make([]string, 0, len(seen))
	for language := range seen {
		languages = append(languages, language)
	}
	sort.Strings(languages)
	return languages, nil
}

func parseAttemptedLanguagesFromLine(line string) []string {
	matches := attemptedLanguagesRE.FindAllStringSubmatch(line, -1)
	var languages []string
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		languages = append(languages, parseLanguagesCSV(match[1])...)
	}
	return languages
}

func parseLanguagesCSV(raw string) []string {
	raw = strings.Trim(raw, `"'`)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(strings.TrimSpace(part), `"'`)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func isAggregateLanguageSelector(language string) bool {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "", "all", "all206", "top50":
		return true
	default:
		return false
	}
}

func parseBenchmarkFiles(files []string) ([]sample, error) {
	var samples []sample
	for _, path := range files {
		fileSamples, err := parseBenchmarkFile(path)
		if err != nil {
			return nil, err
		}
		samples = append(samples, fileSamples...)
	}
	return samples, nil
}

func parseRunResources(files []string) ([]runResource, error) {
	byDir := map[string]*runResource{}
	for _, path := range files {
		base := filepath.Base(path)
		if base != "container.log" && base != "metadata.txt" {
			continue
		}
		dir := filepath.Dir(path)
		resource := byDir[dir]
		if resource == nil {
			resource = &runResource{
				SourceDir: dir,
				Language:  inferLanguageFromRunDir(dir),
			}
			byDir[dir] = resource
		}
		switch base {
		case "container.log":
			if err := parseContainerLogResource(path, resource); err != nil {
				return nil, err
			}
		case "metadata.txt":
			if err := parseMetadataResource(path, resource); err != nil {
				return nil, err
			}
		}
	}
	resources := make([]runResource, 0, len(byDir))
	for _, resource := range byDir {
		resources = append(resources, *resource)
	}
	sort.Slice(resources, func(i, j int) bool {
		return resources[i].SourceDir < resources[j].SourceDir
	})
	return resources, nil
}

func inferLanguageFromRunDir(path string) string {
	base := filepath.Base(path)
	const marker = "real-corpus-bench-"
	idx := strings.LastIndex(base, marker)
	if idx < 0 {
		return ""
	}
	return base[idx+len(marker):]
}

func parseContainerLogResource(path string, resource *runResource) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := newLogScanner(f)
	const rssPrefix = "Maximum resident set size (kbytes):"
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, rssPrefix) {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, rssPrefix))
		rssKB, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("%s: parse max RSS %q: %w", path, value, err)
		}
		if rssKB > resource.MaxRSSKB {
			resource.MaxRSSKB = rssKB
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func parseMetadataResource(path string, resource *runResource) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := newLogScanner(f)
	for scanner.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "exit_code":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("%s: parse exit_code %q: %w", path, value, err)
			}
			resource.ExitCode = &n
		case "oom_killed":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("%s: parse oom_killed %q: %w", path, value, err)
			}
			resource.OOMKilled = &b
		case "memory":
			resource.Memory = value
		case "gomemlimit":
			resource.GOMEMLimit = value
		case "allow_mismatch":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("%s: parse allow_mismatch %q: %w", path, value, err)
			}
			resource.AllowMismatch = &b
		case "skip_mismatch":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("%s: parse skip_mismatch %q: %w", path, value, err)
			}
			resource.SkipMismatch = &b
		case "state_error":
			resource.StateError = value
		case "wall_timed_out", "timed_out":
			if value != "" {
				b, err := strconv.ParseBool(value)
				if err != nil {
					return fmt.Errorf("%s: parse %s %q: %w", path, key, value, err)
				}
				if b {
					resource.WallTimedOut = true
				}
			}
		case "count", "expected_repetitions":
			if value != "" {
				n, err := strconv.Atoi(value)
				if err != nil {
					return fmt.Errorf("%s: parse %s %q: %w", path, key, value, err)
				}
				if n > 0 {
					resource.ExpectedRepetitions = n
				}
			}
		case "command":
			resource.Command = value
			if n := parseCommandCount(value); n > 0 {
				resource.ExpectedRepetitions = n
			}
			if b, ok, err := parseCommandEnvBool(value, "GTS_REAL_CORPUS_BENCH_ALLOW_MISMATCH"); err != nil {
				return fmt.Errorf("%s: parse command allow mismatch: %w", path, err)
			} else if ok {
				resource.AllowMismatch = &b
			}
			if b, ok, err := parseCommandEnvBool(value, "GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH"); err != nil {
				return fmt.Errorf("%s: parse command skip mismatch: %w", path, err)
			} else if ok {
				resource.SkipMismatch = &b
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func parseCommandCount(command string) int {
	fields := strings.Fields(command)
	for i, field := range fields {
		field = strings.Trim(field, `"'`)
		for _, prefix := range []string{"-count=", "--count="} {
			if strings.HasPrefix(field, prefix) {
				n, err := strconv.Atoi(strings.Trim(strings.TrimPrefix(field, prefix), `"'`))
				if err != nil {
					return 0
				}
				return n
			}
		}
		if (field == "-count" || field == "--count") && i+1 < len(fields) {
			n, err := strconv.Atoi(strings.Trim(fields[i+1], `"'`))
			if err != nil {
				return 0
			}
			return n
		}
	}
	return 0
}

func parseCommandEnvBool(command, name string) (bool, bool, error) {
	prefix := name + "="
	for _, field := range strings.Fields(command) {
		field = strings.Trim(field, `"'`)
		if !strings.HasPrefix(field, prefix) {
			continue
		}
		raw := strings.Trim(strings.TrimPrefix(field, prefix), `"'`)
		b, err := strconv.ParseBool(raw)
		return b, true, err
	}
	return false, false, nil
}

func parseBenchmarkFile(path string) ([]sample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var samples []sample
	scanner := newLogScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "BenchmarkParityRealCorpusParse") {
			continue
		}
		s, ok, err := parseBenchmarkLine(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, lineNo, err)
		}
		if !ok {
			continue
		}
		s.Source = path
		s.RunDir = filepath.Dir(path)
		samples = append(samples, s)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return samples, nil
}

func parseFailureFiles(files []string) ([]failureSummary, error) {
	seen := map[string]bool{}
	var failures []failureSummary
	runLanguagesByDir := map[string]map[string]bool{}
	runSourceByDir := map[string]string{}
	for _, path := range files {
		fileFailures, fileLanguages, err := parseFailureFileAndRunLanguages(path)
		if err != nil {
			return nil, err
		}
		dir := filepath.Dir(path)
		if runLanguagesByDir[dir] == nil {
			runLanguagesByDir[dir] = map[string]bool{}
		}
		for _, language := range fileLanguages {
			runLanguagesByDir[dir][language] = true
		}
		if _, ok := runSourceByDir[dir]; !ok || filepath.Base(path) == "container.log" {
			runSourceByDir[dir] = path
		}
		for _, failure := range fileFailures {
			key := strings.Join([]string{failure.RunDir, failure.Language, failure.Kind, failure.File, failure.Detail}, "\x00")
			if seen[key] {
				continue
			}
			seen[key] = true
			failures = append(failures, failure)
		}
	}
	// Exit 1 with no FAIL line naming a language anywhere in a
	// run (a panic or a test timeout) aborts every language in
	// the run. Apply this once per run over all of the run's
	// files, not once per file: a sibling log such as
	// ownership_fixup.log has no FAIL lines but shares the run's
	// exit_code=1, and must not abort languages that completed
	// in container.log. explicitAbortReasonForLanguage applies
	// the same run-level rule at report time.
	runDirs := make([]string, 0, len(runLanguagesByDir))
	for dir := range runLanguagesByDir {
		runDirs = append(runDirs, dir)
	}
	sort.Strings(runDirs)
	for _, dir := range runDirs {
		sourcePath := runSourceByDir[dir]
		if siblingMetadataExitCode(sourcePath) != 1 {
			continue
		}
		hasAnyBenchmarkFailure := false
		for _, failure := range failures {
			if failure.Kind == readinessBenchmarkRunAborted && failureRunDir(failure) == dir {
				hasAnyBenchmarkFailure = true
				break
			}
		}
		if hasAnyBenchmarkFailure {
			continue
		}
		languages := make([]string, 0, len(runLanguagesByDir[dir]))
		for language := range runLanguagesByDir[dir] {
			languages = append(languages, language)
		}
		sort.Strings(languages)
		for _, language := range languages {
			failure := failureSummary{
				Language: language,
				Kind:     readinessBenchmarkRunAborted,
				Detail:   "exit code 1: no benchmark FAIL line named a language",
				Source:   sourcePath,
				RunDir:   dir,
			}
			key := strings.Join([]string{failure.RunDir, failure.Language, failure.Kind, failure.File, failure.Detail}, "\x00")
			if seen[key] {
				continue
			}
			seen[key] = true
			failures = append(failures, failure)
		}
	}
	sort.Slice(failures, func(i, j int) bool {
		if failures[i].Language != failures[j].Language {
			return failures[i].Language < failures[j].Language
		}
		if failures[i].File != failures[j].File {
			return failures[i].File < failures[j].File
		}
		return failures[i].Source < failures[j].Source
	})
	return failures, nil
}

func parseFailureFileAndRunLanguages(path string) ([]failureSummary, []string, error) {
	if strings.EqualFold(filepath.Base(path), "metadata.txt") {
		failures, err := parseMetadataFailureFile(path)
		if err != nil {
			return nil, nil, err
		}
		return failures, siblingMetadataLanguages(path), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	var failures []failureSummary
	scanner := newLogScanner(f)
	lineNo := 0
	currentSuite := ""
	currentLanguage := ""
	reportedAborted := map[string]bool{}
	siblingExitCode := siblingMetadataExitCode(path)
	runLanguages := map[string]bool{}
	for _, language := range siblingMetadataLanguages(path) {
		runLanguages[language] = true
	}
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if m := benchmarkRunRE.FindStringSubmatch(line); m != nil {
			currentSuite = m[1]
			currentLanguage = m[2]
			runLanguages[m[2]] = true
			continue
		}
		if m := benchmarkFailureRE.FindStringSubmatch(line); m != nil {
			currentSuite = ""
			currentLanguage = m[2]
			runLanguages[m[2]] = true
			abortKey := m[1] + "\x00" + m[2]
			if siblingExitCode == 1 && !reportedAborted[abortKey] {
				reportedAborted[abortKey] = true
				failures = append(failures, failureSummary{
					Language: m[2],
					Kind:     readinessBenchmarkRunAborted,
					Detail:   "exit code 1: " + line,
					Source:   fmt.Sprintf("%s:%d", path, lineNo),
					RunDir:   filepath.Dir(path),
				})
			}
			continue
		}
		m := structuralParityMismatchRE.FindStringSubmatch(line)
		if m != nil {
			failures = append(failures, failureSummary{
				Language: m[1],
				Kind:     readinessParityBlocked,
				File:     m[2],
				Detail:   strings.TrimSpace(m[3]),
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		m = knownMismatchRE.FindStringSubmatch(line)
		if m != nil && currentLanguage != "" {
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessParityBlocked,
				Detail:   "known mismatch: " + strings.TrimSpace(m[1]),
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		m = gotreesitterTruncatedRE.FindStringSubmatch(line)
		if m != nil {
			failures = append(failures, failureSummary{
				Language: m[1],
				Kind:     readinessParityBlocked,
				File:     m[2],
				Detail:   "gotreesitter full parse truncated: " + strings.TrimSpace(m[3]),
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		m = noCorpusFilesRE.FindStringSubmatch(line)
		if m != nil && currentLanguage != "" {
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessCorpusUnavailable,
				Detail:   strings.TrimSpace(m[0]),
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		m = skippedMismatchFilesRE.FindStringSubmatch(line)
		if m != nil && currentLanguage != "" {
			detail := "strict parity filtered files; skipped=" + strings.TrimSpace(m[1])
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessParityBlocked,
				File:     firstNoParityCleanFailureFile(currentLanguage, m[1]),
				Detail:   detail,
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		m = noParityCleanFilesRE.FindStringSubmatch(line)
		if m != nil && currentLanguage != "" {
			detail := "selected no parity-clean files; skipped=" + strings.TrimSpace(m[1])
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessParityBlocked,
				File:     firstNoParityCleanFailureFile(currentLanguage, m[1]),
				Detail:   detail,
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		if currentSuite != "IncrementalSingleByteEdit" || currentLanguage == "" {
			continue
		}
		if m := editCandidateSkipRE.FindStringSubmatch(line); m != nil {
			detail := "single-byte edit candidate skipped: candidate=" + strings.TrimSpace(m[2])
			kind := readinessIncompleteMeasurement
			if realCorpusEditCandidateParityBlocked(detail) {
				kind = readinessParityBlocked
				detail = "single-byte edit parity failed: candidate=" + strings.TrimSpace(m[2])
			}
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     kind,
				File:     normalizeRealCorpusFailureFile(currentLanguage, m[1]),
				Detail:   detail,
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		if m := editSiteSkipRE.FindStringSubmatch(line); m != nil {
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessIncompleteMeasurement,
				File:     normalizeRealCorpusFailureFile(currentLanguage, m[1]),
				Detail:   "no single-byte incremental edit site matched benchmark constraints",
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
			continue
		}
		if noSelectedEditSitesRE.MatchString(line) {
			failures = append(failures, failureSummary{
				Language: currentLanguage,
				Kind:     readinessIncompleteMeasurement,
				Detail:   strings.TrimSpace(noSelectedEditSitesRE.FindString(line)),
				Source:   fmt.Sprintf("%s:%d", path, lineNo),
				RunDir:   filepath.Dir(path),
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	languages := make([]string, 0, len(runLanguages))
	for language := range runLanguages {
		languages = append(languages, language)
	}
	sort.Strings(languages)
	return failures, languages, nil
}

// siblingMetadataExitCode returns the exit_code recorded in the
// metadata.txt next to a log file, or 0 when there is none. It lets
// parseFailureFileAndRunLanguages attribute a benchmark FAIL line to its run only
// when the run actually exited 1.
func siblingMetadataExitCode(path string) int {
	values, err := parseMetadataFile(filepath.Join(filepath.Dir(path), "metadata.txt"))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(values["exit_code"]))
	if err != nil {
		return 0
	}
	return n
}

// siblingMetadataLanguages returns the non-aggregate languages the
// metadata.txt next to a log file selected for its run.
func siblingMetadataLanguages(path string) []string {
	values, err := parseMetadataFile(filepath.Join(filepath.Dir(path), "metadata.txt"))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var languages []string
	add := func(language string) {
		language = strings.TrimSpace(language)
		if language == "" || seen[language] || isAggregateLanguageSelector(language) {
			return
		}
		seen[language] = true
		languages = append(languages, language)
	}
	for _, language := range parseAttemptedLanguagesFromLine(values["command"]) {
		add(language)
	}
	add(metadataLanguage(values))
	return languages
}

func firstNoParityCleanFailureFile(language, skipped string) string {
	skipped = strings.TrimSpace(skipped)
	if skipped == "" {
		return ""
	}
	idx := strings.Index(skipped, "(")
	if idx < 0 {
		return normalizeRealCorpusFailureFile(language, skipped)
	}
	return normalizeRealCorpusFailureFile(language, skipped[:idx])
}

func realCorpusEditCandidateParityBlocked(detail string) bool {
	return strings.Contains(detail, "gotreesitter incremental mismatch against fresh") ||
		strings.Contains(detail, "C incremental mismatch against fresh") ||
		strings.Contains(detail, "fresh structural mismatch")
}

func normalizeRealCorpusFailureFile(language, file string) string {
	file = filepath.ToSlash(strings.TrimSpace(file))
	if file == "" {
		return ""
	}
	if prefix := language + "/"; strings.HasPrefix(file, prefix) {
		return strings.TrimPrefix(file, prefix)
	}
	if marker := "/" + language + "/"; strings.Contains(file, marker) {
		_, after, _ := strings.Cut(file, marker)
		return after
	}
	return file
}

func parseMetadataFailureFile(path string) ([]failureSummary, error) {
	values, err := parseMetadataFile(path)
	if err != nil {
		return nil, err
	}
	exitCode := strings.TrimSpace(values["exit_code"])
	stateError := strings.TrimSpace(values["state_error"])
	wallTimedOut := false
	for _, key := range []string{"wall_timed_out", "timed_out"} {
		if b, err := strconv.ParseBool(strings.TrimSpace(values[key])); err == nil && b {
			wallTimedOut = true
		}
	}
	oomKilledTrue := false
	if b, err := strconv.ParseBool(strings.TrimSpace(values["oom_killed"])); err == nil && b {
		oomKilledTrue = true
	}
	if exitCode == "" || exitCode == "0" {
		if stateError == "" && !wallTimedOut && !oomKilledTrue {
			return nil, nil
		}
	}
	if exitCode == "1" && stateError == "" && !wallTimedOut && !oomKilledTrue {
		// One language's test failure exits the whole container 1
		// while siblings complete. The per-language FAIL lines in
		// container.log (recorded by parseFailureFileAndRunLanguages) carry the
		// abort for the failing language; naming only the first
		// attempted language here would abort a sibling instead.
		return nil, nil
	}
	language := metadataLanguage(values)
	if language == "" {
		return nil, nil
	}
	command := strings.TrimSpace(values["command"])
	detail := fmt.Sprintf("benchmark container exited with code %s", exitCode)
	if exitCode == "" {
		detail = "benchmark container ended without an exit code"
	} else if exitCode == "124" && strings.Contains(command, "timeout ") {
		detail = "benchmark command timed out with exit code 124"
	} else if exitCode == "137" && strings.Contains(command, "timeout ") {
		detail = "benchmark command exceeded timeout kill grace and exited with code 137"
	}
	if oomKilled := strings.TrimSpace(values["oom_killed"]); oomKilled != "" {
		detail += fmt.Sprintf(" (oom_killed=%s)", oomKilled)
	}
	if wallTimedOut {
		detail += " (wall_timed_out=true)"
	}
	if stateError != "" {
		detail += fmt.Sprintf(": %s", stateError)
	}
	return []failureSummary{{
		Language: language,
		Kind:     readinessBenchmarkRunAborted,
		Detail:   detail,
		Source:   path,
		RunDir:   filepath.Dir(path),
	}}, nil
}

func parseMetadataFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := map[string]string{}
	scanner := newLogScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return values, nil
}

func newLogScanner(f *os.File) *bufio.Scanner {
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), logScannerMaxTokenSize)
	return scanner
}

func metadataLanguage(values map[string]string) string {
	label := strings.TrimSpace(values["label"])
	if strings.HasPrefix(label, "real-corpus-bench-") {
		return strings.TrimPrefix(label, "real-corpus-bench-")
	}
	for _, language := range parseAttemptedLanguagesFromLine(values["command"]) {
		if !isAggregateLanguageSelector(language) {
			return language
		}
	}
	return ""
}

func parseBenchmarkLine(line string) (sample, bool, error) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return sample{}, false, nil
	}
	suite, lang, backend, ok := parseBenchmarkName(fields[0])
	if !ok {
		return sample{}, false, nil
	}
	iterations, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return sample{}, false, fmt.Errorf("parse iteration count %q: %w", fields[1], err)
	}
	metrics := make(map[string]float64)
	for i := 2; i+1 < len(fields); i += 2 {
		value, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			continue
		}
		unit := fields[i+1]
		metrics[unit] = value
	}
	return sample{Suite: suite, Language: lang, Backend: backend, Iterations: iterations, Metrics: metrics}, true, nil
}

func parseBenchmarkName(name string) (suite, language, backend string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 3 {
		return "", "", "", false
	}
	const prefix = "BenchmarkParityRealCorpusParse"
	if !strings.HasPrefix(parts[0], prefix) {
		return "", "", "", false
	}
	suite = strings.TrimPrefix(parts[0], prefix)
	backend = benchmarkSuffixRE.ReplaceAllString(parts[2], "")
	return suite, parts[1], backend, true
}

func buildReport(inputs []string, samples []sample, resources []runResource, failures []failureSummary, attemptedLanguages []string) report {
	grouped := make(map[key][]sample)
	for _, s := range samples {
		k := key{suite: s.Suite, language: s.Language, backend: s.Backend}
		grouped[k] = append(grouped[k], s)
	}

	summaries := make([]benchmarkSummary, 0, len(grouped))
	for k, group := range grouped {
		summaries = append(summaries, benchmarkSummary{
			Suite:      k.suite,
			Language:   k.language,
			Backend:    k.backend,
			Iterations: summarizeIterations(group),
			Metrics:    summarizeMetrics(group),
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		a, b := summaries[i], summaries[j]
		if a.Language != b.Language {
			return a.Language < b.Language
		}
		if a.Suite != b.Suite {
			return a.Suite < b.Suite
		}
		return a.Backend < b.Backend
	})

	return report{
		GeneratedAt:        time.Now().UTC().Format(time.RFC3339),
		Inputs:             inputs,
		Samples:            len(samples),
		Runs:               resources,
		AttemptedLanguages: attemptedLanguages,
		Failures:           failures,
		Benchmarks:         summaries,
		Languages:          buildLanguageReports(summaries, samples, resources, failures, attemptedLanguages),
	}
}

func summarizeMetrics(samples []sample) map[string]metricSummary {
	valuesByName := make(map[string][]float64)
	for _, s := range samples {
		for name, value := range s.Metrics {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			valuesByName[name] = append(valuesByName[name], value)
		}
	}
	out := make(map[string]metricSummary, len(valuesByName))
	for name, values := range valuesByName {
		out[name] = summarizeValues(values)
	}
	return out
}

func summarizeIterations(samples []sample) metricSummary {
	values := make([]float64, 0, len(samples))
	for _, s := range samples {
		if s.Iterations > 0 {
			values = append(values, float64(s.Iterations))
		}
	}
	return summarizeValues(values)
}

func summarizeValues(values []float64) metricSummary {
	if len(values) == 0 {
		return metricSummary{}
	}
	sort.Float64s(values)
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	mean := sum / float64(len(values))
	median := medianSorted(values)
	stddev := 0.0
	if len(values) > 1 {
		sumSquares := 0.0
		for _, value := range values {
			delta := value - mean
			sumSquares += delta * delta
		}
		stddev = math.Sqrt(sumSquares / float64(len(values)-1))
	}
	deviations := make([]float64, len(values))
	for i, value := range values {
		deviations[i] = math.Abs(value - median)
	}
	sort.Float64s(deviations)
	medianAbsDev := medianSorted(deviations)
	relStdDev := 0.0
	if mean != 0 {
		relStdDev = stddev / math.Abs(mean)
	}
	relMedianAbsDev := 0.0
	if median != 0 {
		relMedianAbsDev = medianAbsDev / math.Abs(median)
	}
	return metricSummary{
		Samples:         len(values),
		Median:          median,
		Mean:            mean,
		Min:             values[0],
		Max:             values[len(values)-1],
		StdDev:          stddev,
		RelStdDev:       relStdDev,
		MedianAbsDev:    medianAbsDev,
		RelMedianAbsDev: relMedianAbsDev,
	}
}

func medianSorted(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	median := values[len(values)/2]
	if len(values)%2 == 0 {
		median = (values[len(values)/2-1] + values[len(values)/2]) / 2
	}
	return median
}

// benchmarkSampleCounts returns the total ns/op sample counts for the Go
// (gotreesitter) and C (tree-sitter-c) backends for one language.
func benchmarkSampleCounts(byKey map[key]benchmarkSummary, language string) (goSamples, cSamples int) {
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		if summary, ok := byKey[key{suite: suite, language: language, backend: "gotreesitter"}]; ok {
			if metric, ok := summary.Metrics["ns/op"]; ok {
				goSamples += metric.Samples
			}
		}
		if summary, ok := byKey[key{suite: suite, language: language, backend: "tree-sitter-c"}]; ok {
			if metric, ok := summary.Metrics["ns/op"]; ok {
				cSamples += metric.Samples
			}
		}
	}
	return goSamples, cSamples
}

// suitesWithSamples lists the suites that have ns/op samples for one
// language and backend.
func suitesWithSamples(byKey map[key]benchmarkSummary, language, backend string) []string {
	var suites []string
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		if summary, ok := byKey[key{suite: suite, language: language, backend: backend}]; ok {
			if metric, ok := summary.Metrics["ns/op"]; ok && metric.Samples > 0 {
				suites = append(suites, suite)
			}
		}
	}
	return suites
}

func sampleRunDir(s sample) string {
	if s.RunDir != "" {
		return s.RunDir
	}
	if s.Source != "" {
		return filepath.Dir(s.Source)
	}
	return ""
}

func failureRunDir(f failureSummary) string {
	if f.RunDir != "" {
		return f.RunDir
	}
	if f.Source == "" {
		return ""
	}
	src := f.Source
	if idx := strings.LastIndex(src, ":"); idx > 0 && idx+1 < len(src) {
		allDigits := true
		for _, ch := range src[idx+1:] {
			if ch < '0' || ch > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			src = src[:idx]
		}
	}
	dir := filepath.Dir(src)
	if dir == "." {
		return ""
	}
	return dir
}

func (r runResource) timedOut() bool {
	if r.WallTimedOut {
		return true
	}
	if r.ExitCode != nil && (*r.ExitCode == 124 || *r.ExitCode == 137) && strings.Contains(r.Command, "timeout ") {
		return true
	}
	return false
}

func runResourceAbortReason(r *runResource) string {
	if r == nil {
		return "missing completion evidence: no run metadata found for the sample run directory"
	}
	if r.StateError != "" {
		return fmt.Sprintf("state error: %s", r.StateError)
	}
	if r.timedOut() {
		if r.ExitCode != nil {
			return fmt.Sprintf("timeout recorded (exit code %d)", *r.ExitCode)
		}
		return "timeout recorded"
	}
	if r.OOMKilled != nil && *r.OOMKilled {
		return "OOM-killed"
	}
	if r.ExitCode == nil {
		return "missing completion evidence: no exit_code recorded for the run"
	}
	if *r.ExitCode == 1 {
		// Exit 1 usually means one language's benchmark called
		// t.Fatalf while sibling languages completed. It is not a
		// run-wide abort; explicitAbortsForLanguage decides per
		// language from the run's FAIL lines (or single-language
		// coverage) instead.
		return ""
	}
	if *r.ExitCode != 0 {
		return fmt.Sprintf("exit code %d", *r.ExitCode)
	}
	return ""
}

// explicitAbortReasonForLanguage returns the abort reason a run
// contributes for one language, or "" when the run does not abort that
// language. State errors, timeouts, OOM kills and exits other than 1
// abort every language in the run. Exit 1 aborts
// only a language the run has a benchmark FAIL line for (or a language
// the run covers alone), unless no FAIL line in the run names any
// language, in which case it aborts every language in the run.
func explicitAbortReasonForLanguage(language string, r *runResource, failures []failureSummary) string {
	if r == nil {
		return ""
	}
	if r.StateError != "" || r.timedOut() || (r.OOMKilled != nil && *r.OOMKilled) {
		return runResourceAbortReason(r)
	}
	if r.ExitCode == nil {
		// Missing completion evidence cannot qualify a run (see
		// analyzeBenchRuns), but it is not an explicit abort and
		// does not block a sibling run that completes.
		return ""
	}
	if *r.ExitCode == 1 {
		if runHasBenchmarkFailureForLanguage(language, r, failures) || runCoversLanguageAlone(language, r) || !runHasAnyBenchmarkFailure(r, failures) {
			return "exit code 1"
		}
		return ""
	}
	if *r.ExitCode != 0 {
		return runResourceAbortReason(r)
	}
	return ""
}

func runHasBenchmarkFailureForLanguage(language string, r *runResource, failures []failureSummary) bool {
	for _, failure := range failures {
		if failure.Language != language || failure.Kind != readinessBenchmarkRunAborted {
			continue
		}
		if failureRunDir(failure) == r.SourceDir {
			return true
		}
	}
	return false
}

func runHasAnyBenchmarkFailure(r *runResource, failures []failureSummary) bool {
	for _, failure := range failures {
		if failure.Kind != readinessBenchmarkRunAborted {
			continue
		}
		if failureRunDir(failure) == r.SourceDir {
			return true
		}
	}
	return false
}

func runCoversLanguageAlone(language string, r *runResource) bool {
	languages := map[string]bool{}
	for _, lang := range parseAttemptedLanguagesFromLine(r.Command) {
		if !isAggregateLanguageSelector(lang) {
			languages[lang] = true
		}
	}
	if len(languages) > 0 {
		return len(languages) == 1 && languages[language]
	}
	return r.Language == language
}

func benchRunPairingCounts(samples []sample) map[key]int {
	counts := make(map[key]int)
	for _, s := range samples {
		if _, ok := s.Metrics["ns/op"]; !ok {
			continue
		}
		counts[key{suite: s.Suite, language: s.Language, backend: s.Backend}]++
	}
	return counts
}

func runPairingComplete(language string, samples []sample, expected int) (bool, string) {
	if expected < 1 {
		expected = 1
	}
	counts := benchRunPairingCounts(samples)
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		goCount := counts[key{suite: suite, language: language, backend: "gotreesitter"}]
		cCount := counts[key{suite: suite, language: language, backend: "tree-sitter-c"}]
		for _, backend := range []string{"gotreesitter", "tree-sitter-c"} {
			got := counts[key{suite: suite, language: language, backend: backend}]
			if got < expected {
				return false, fmt.Sprintf("missing or incomplete %s/%s samples: got %d, want at least %d from a single run", suite, backend, got, expected)
			}
		}
		if goCount != cCount {
			return false, fmt.Sprintf("unpaired %s samples: got %d gotreesitter and %d tree-sitter-c samples, want equal counts from a single run", suite, goCount, cCount)
		}
	}
	return true, ""
}

func runPairingMinCount(language string, samples []sample) int {
	counts := benchRunPairingCounts(samples)
	minCount := 0
	first := true
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		for _, backend := range []string{"gotreesitter", "tree-sitter-c"} {
			got := counts[key{suite: suite, language: language, backend: backend}]
			if first || got < minCount {
				minCount = got
				first = false
			}
		}
	}
	return minCount
}

func summarizeSamplesByKey(samples []sample) map[key]benchmarkSummary {
	grouped := make(map[key][]sample)
	for _, s := range samples {
		k := key{suite: s.Suite, language: s.Language, backend: s.Backend}
		grouped[k] = append(grouped[k], s)
	}
	out := make(map[key]benchmarkSummary, len(grouped))
	for k, group := range grouped {
		out[k] = benchmarkSummary{
			Suite:      k.suite,
			Language:   k.language,
			Backend:    k.backend,
			Iterations: summarizeIterations(group),
			Metrics:    summarizeMetrics(group),
		}
	}
	return out
}

type benchRunAnalysis struct {
	hasIdentifiedRuns        bool
	hasAnonymousSamples      bool
	qualifyingRuns           []string
	abortReasons             []string
	pairingReasons           []string
	firstAbortRun            string
	firstPairingRun          string
	anonymousExpected        int
	anonymousMinCount        int
	explicitAbortReasons     []string
	firstExplicitAbortSource string
}

func analyzeBenchRuns(language string, samples []sample, resourcesByDir map[string]runResource, languageResources []runResource) benchRunAnalysis {
	var analysis benchRunAnalysis
	if len(samples) == 0 {
		return analysis
	}
	byRun := make(map[string][]sample)
	seenRun := make(map[string]bool)
	var runIDs []string
	for _, s := range samples {
		runID := sampleRunDir(s)
		if !seenRun[runID] {
			seenRun[runID] = true
			runIDs = append(runIDs, runID)
		}
		byRun[runID] = append(byRun[runID], s)
	}
	sort.Strings(runIDs)
	for _, runID := range runIDs {
		group := byRun[runID]
		if runID == "" {
			analysis.hasAnonymousSamples = true
			expected := 0
			for i := range languageResources {
				resource := &languageResources[i]
				if runResourceAbortReason(resource) == "" && resource.ExpectedRepetitions > expected {
					expected = resource.ExpectedRepetitions
				}
			}
			analysis.anonymousExpected = expected
			analysis.anonymousMinCount = runPairingMinCount(language, group)
			continue
		}
		analysis.hasIdentifiedRuns = true
		var resourcePtr *runResource
		if resource, ok := resourcesByDir[runID]; ok {
			resourceCopy := resource
			resourcePtr = &resourceCopy
		}
		if reason := runResourceAbortReason(resourcePtr); reason != "" {
			analysis.abortReasons = append(analysis.abortReasons, fmt.Sprintf("run %s: %s", runID, reason))
			if analysis.firstAbortRun == "" {
				analysis.firstAbortRun = runID
			}
			continue
		}
		expected := 1
		if resourcePtr != nil && resourcePtr.ExpectedRepetitions > 0 {
			expected = resourcePtr.ExpectedRepetitions
		}
		if complete, reason := runPairingComplete(language, group, expected); !complete {
			analysis.pairingReasons = append(analysis.pairingReasons, fmt.Sprintf("run %s: %s", runID, reason))
			if analysis.firstPairingRun == "" {
				analysis.firstPairingRun = runID
			}
			continue
		}
		analysis.qualifyingRuns = append(analysis.qualifyingRuns, runID)
	}
	return analysis
}

// explicitAbortsForLanguage lists the runs of one language that carry an
// explicit abort signal: a state error, a timeout, an OOM kill, or a non-zero
// exit. A run belongs to the language when it printed samples for it, when
// its run folder is filed under it, or when its metadata failure names it.
// A run that only lacks completion evidence is not listed: it cannot
// qualify, but it does not block a run that does. Runs are not ordered, so
// a completed run never supersedes an aborted one.
func explicitAbortsForLanguage(language string, samples []sample, resourcesByDir map[string]runResource, languageResources []runResource, failures []failureSummary) (reasons []string, firstSource string) {
	seen := map[string]bool{}
	add := func(runDir, reason, source string) {
		if runDir != "" {
			if seen[runDir] {
				return
			}
			seen[runDir] = true
			reason = fmt.Sprintf("run %s: %s", runDir, reason)
		}
		if len(reasons) == 0 {
			firstSource = source
		}
		reasons = append(reasons, reason)
	}
	var sampleRuns []string
	seenSampleRun := map[string]bool{}
	for _, s := range samples {
		if s.Language != language {
			continue
		}
		runDir := sampleRunDir(s)
		if runDir == "" || seenSampleRun[runDir] {
			continue
		}
		seenSampleRun[runDir] = true
		sampleRuns = append(sampleRuns, runDir)
	}
	sort.Strings(sampleRuns)
	for _, runDir := range sampleRuns {
		resource, ok := resourcesByDir[runDir]
		if !ok {
			continue
		}
		if reason := explicitAbortReasonForLanguage(language, &resource, failures); reason != "" {
			add(runDir, reason, runDir)
		}
	}
	for i := range languageResources {
		resource := &languageResources[i]
		if reason := explicitAbortReasonForLanguage(language, resource, failures); reason != "" {
			add(resource.SourceDir, reason, resource.SourceDir)
		}
	}
	for _, failure := range failures {
		if failure.Language != language || failure.Kind != readinessBenchmarkRunAborted {
			continue
		}
		add(failureRunDir(failure), failure.Detail, failure.Source)
	}
	return reasons, firstSource
}

const historicalLogDiagnosticNote = "Reports reconstructed from historical logs lacking completion metadata are diagnostic-only and cannot contribute a passing readiness count."

func applyBenchRunAborted(lr languageReport, detail, source string) languageReport {
	_, failureExpectation := classifyFailure(failureSummary{Kind: readinessBenchmarkRunAborted})
	expectation := failureExpectation + " " + historicalLogDiagnosticNote
	lr.Readiness = readinessBenchmarkRunAborted
	if lr.Failure == "" {
		lr.Failure = detail
		lr.FailureSource = source
		lr.Expectation = expectation
		if detail != "" {
			lr.Expectation += " " + detail
		}
	} else {
		lr.Failure += "; " + detail
		if !strings.Contains(lr.Expectation, failureExpectation) {
			lr.Expectation += " " + expectation
		}
		if lr.FailureSource == "" {
			lr.FailureSource = source
		}
	}
	return lr
}

func applyBenchRunIncompletePairing(lr languageReport, detail, source string) languageReport {
	expectation := "No single completed run has matching gotreesitter and tree-sitter-c samples for Full, IncrementalSingleByteEdit, and IncrementalNoEdit; do not combine partial runs into apparent completeness. " + historicalLogDiagnosticNote
	lr.Readiness = readinessIncompleteMeasurement
	if lr.Failure == "" {
		lr.Failure = detail
		lr.FailureSource = source
		lr.Expectation = expectation
	} else {
		lr.Failure += "; " + detail
		if !strings.Contains(lr.Expectation, expectation) {
			lr.Expectation += " " + expectation
		}
		if lr.FailureSource == "" {
			lr.FailureSource = source
		}
	}
	return lr
}

func applyBenchRunReadinessOverrides(lr languageReport, analysis benchRunAnalysis, resources []runResource) languageReport {
	if lr.Readiness == readinessParityBlocked || lr.Readiness == readinessCorpusUnavailable || lr.Readiness == readinessBenchmarkRunAborted {
		return lr
	}
	// Worst-run rule for aborted runs: an explicitly aborted run blocks the
	// verdict even when another run of the language completed. The ratios
	// of the completed run stay in the row as diagnostics.
	if len(analysis.explicitAbortReasons) > 0 {
		return applyBenchRunAborted(lr, strings.Join(analysis.explicitAbortReasons, "; "), analysis.firstExplicitAbortSource)
	}
	if analysis.hasIdentifiedRuns {
		if len(analysis.qualifyingRuns) > 0 {
			return lr
		}
		if len(analysis.abortReasons) > 0 {
			return applyBenchRunAborted(lr, strings.Join(analysis.abortReasons, "; "), analysis.firstAbortRun)
		}
		if len(analysis.pairingReasons) > 0 && lr.Readiness != readinessIncompleteMeasurement {
			return applyBenchRunIncompletePairing(lr, strings.Join(analysis.pairingReasons, "; "), analysis.firstPairingRun)
		}
		return lr
	}
	if analysis.hasAnonymousSamples {
		if analysis.anonymousExpected > 1 && analysis.anonymousMinCount >= 1 && analysis.anonymousMinCount < analysis.anonymousExpected && lr.Readiness != readinessIncompleteMeasurement {
			detail := fmt.Sprintf("incomplete backend repetitions: got %d samples in the smallest suite/backend lane, want at least %d from a single run", analysis.anonymousMinCount, analysis.anonymousExpected)
			source := ""
			for i := range resources {
				resource := &resources[i]
				if runResourceAbortReason(resource) == "" && resource.ExpectedRepetitions > 0 {
					source = resource.SourceDir
					break
				}
			}
			return applyBenchRunIncompletePairing(lr, detail, source)
		}
	}
	return lr
}

func buildLanguageReports(summaries []benchmarkSummary, allSamples []sample, resources []runResource, failures []failureSummary, attemptedLanguages []string) []languageReport {
	byKey := make(map[key]benchmarkSummary, len(summaries))
	languages := map[string]bool{}
	for _, s := range summaries {
		byKey[key{suite: s.Suite, language: s.Language, backend: s.Backend}] = s
		languages[s.Language] = true
	}
	resourcesByLanguage := make(map[string][]runResource)
	for _, resource := range resources {
		if resource.Language == "" {
			continue
		}
		resourcesByLanguage[resource.Language] = append(resourcesByLanguage[resource.Language], resource)
		languages[resource.Language] = true
	}
	resourcesByDir := make(map[string]runResource, len(resources))
	for _, resource := range resources {
		if resource.SourceDir != "" {
			resourcesByDir[resource.SourceDir] = resource
		}
	}
	attemptedLanguageSet := map[string]bool{}
	for _, language := range attemptedLanguages {
		if !isAggregateLanguageSelector(language) {
			languages[language] = true
			attemptedLanguageSet[language] = true
		}
	}
	firstFailureByLanguage := map[string]failureSummary{}
	for _, failure := range failures {
		if existing, ok := firstFailureByLanguage[failure.Language]; !ok || failurePrecedence(failure) < failurePrecedence(existing) {
			firstFailureByLanguage[failure.Language] = failure
		}
		languages[failure.Language] = true
	}
	names := make([]string, 0, len(languages))
	for name := range languages {
		names = append(names, name)
	}
	sort.Strings(names)

	reports := make([]languageReport, 0, len(names))
	for _, name := range names {
		lr := languageReport{
			Language:       name,
			GoSuiteMetrics: map[string]map[string]float64{},
			CSuiteMetrics:  map[string]map[string]float64{},
		}
		var samplesForLanguage []sample
		for _, sampleForLanguage := range allSamples {
			if sampleForLanguage.Language == name {
				samplesForLanguage = append(samplesForLanguage, sampleForLanguage)
			}
		}
		analysis := analyzeBenchRuns(name, samplesForLanguage, resourcesByDir, resourcesByLanguage[name])
		analysis.explicitAbortReasons, analysis.firstExplicitAbortSource = explicitAbortsForLanguage(name, samplesForLanguage, resourcesByDir, resourcesByLanguage[name], failures)
		effectiveByKey := byKey
		if analysis.hasIdentifiedRuns && len(analysis.qualifyingRuns) > 0 {
			qualifyingRuns := make(map[string]bool, len(analysis.qualifyingRuns))
			for _, runDir := range analysis.qualifyingRuns {
				qualifyingRuns[runDir] = true
			}
			var qualifyingSamples []sample
			for _, sampleForLanguage := range samplesForLanguage {
				if qualifyingRuns[sampleRunDir(sampleForLanguage)] {
					qualifyingSamples = append(qualifyingSamples, sampleForLanguage)
				}
			}
			effectiveByKey = summarizeSamplesByKey(qualifyingSamples)
		}
		lr.FullGoNanos = medianMetric(effectiveByKey, "Full", name, "gotreesitter", "ns/op")
		lr.FullCNanos = medianMetric(effectiveByKey, "Full", name, "tree-sitter-c", "ns/op")
		lr.EditGoNanos = medianMetric(effectiveByKey, "IncrementalSingleByteEdit", name, "gotreesitter", "ns/op")
		lr.EditCNanos = medianMetric(effectiveByKey, "IncrementalSingleByteEdit", name, "tree-sitter-c", "ns/op")
		lr.NoEditGoNanos = medianMetric(effectiveByKey, "IncrementalNoEdit", name, "gotreesitter", "ns/op")
		lr.NoEditCNanos = medianMetric(effectiveByKey, "IncrementalNoEdit", name, "tree-sitter-c", "ns/op")
		lr.FullRatio = ratio(lr.FullGoNanos, lr.FullCNanos)
		lr.EditRatio = ratio(lr.EditGoNanos, lr.EditCNanos)
		lr.NoEditRatio = ratio(lr.NoEditGoNanos, lr.NoEditCNanos)
		// Readiness must hold in every qualifying run on its own: pooled
		// medians across runs can mask a failing run (and can even
		// exceed every run's own ratio). Keep the pooled medians for
		// diagnostics, but seed each lane from the first qualifying
		// run and take later lanes only when a later qualifying run
		// is worse, so each reported ratio still equals its Go/C
		// ns/op values.
		// An explicitly aborted run also blocks the verdict; applyBenchRunReadinessOverrides applies that.
		if analysis.hasIdentifiedRuns && len(analysis.qualifyingRuns) > 0 {
			fullSeeded, editSeeded, noEditSeeded := false, false, false
			for _, runDir := range analysis.qualifyingRuns {
				var runSamples []sample
				for _, s := range samplesForLanguage {
					if sampleRunDir(s) == runDir {
						runSamples = append(runSamples, s)
					}
				}
				runByKey := summarizeSamplesByKey(runSamples)
				fullGo := medianMetric(runByKey, "Full", name, "gotreesitter", "ns/op")
				fullC := medianMetric(runByKey, "Full", name, "tree-sitter-c", "ns/op")
				if r := ratio(fullGo, fullC); !fullSeeded || r > lr.FullRatio {
					lr.FullRatio = r
					lr.FullGoNanos = fullGo
					lr.FullCNanos = fullC
					fullSeeded = true
				}
				editGo := medianMetric(runByKey, "IncrementalSingleByteEdit", name, "gotreesitter", "ns/op")
				editC := medianMetric(runByKey, "IncrementalSingleByteEdit", name, "tree-sitter-c", "ns/op")
				if r := ratio(editGo, editC); !editSeeded || r > lr.EditRatio {
					lr.EditRatio = r
					lr.EditGoNanos = editGo
					lr.EditCNanos = editC
					editSeeded = true
				}
				noEditGo := medianMetric(runByKey, "IncrementalNoEdit", name, "gotreesitter", "ns/op")
				noEditC := medianMetric(runByKey, "IncrementalNoEdit", name, "tree-sitter-c", "ns/op")
				if r := ratio(noEditGo, noEditC); !noEditSeeded || r > lr.NoEditRatio {
					lr.NoEditRatio = r
					lr.NoEditGoNanos = noEditGo
					lr.NoEditCNanos = noEditC
					noEditSeeded = true
				}
			}
		}
		lr.WorstRatio = maxFloat(lr.FullRatio, lr.EditRatio, lr.NoEditRatio)
		lr.MinNSOpSamples, lr.MaxNSOpRelStdDev, lr.MaxNSOpRelMedianAbsDev, lr.QualityNotes = languageQuality(effectiveByKey, name)
		if analysis.hasIdentifiedRuns && len(analysis.qualifyingRuns) > 1 {
			lr.QualityNotes = appendUnique(lr.QualityNotes, fmt.Sprintf("%d qualifying runs; verdict uses the worst run", len(analysis.qualifyingRuns)))
		}
		for _, resource := range resourcesByLanguage[name] {
			if resource.MaxRSSKB > lr.MaxRSSKB {
				lr.MaxRSSKB = resource.MaxRSSKB
			}
			if resource.OOMKilled != nil && *resource.OOMKilled {
				lr.OOMKilled = true
			}
			if resource.AllowMismatch != nil && *resource.AllowMismatch {
				lr.QualityNotes = appendUnique(lr.QualityNotes, "parity precheck disabled")
			}
			if resource.SkipMismatch != nil && *resource.SkipMismatch {
				lr.QualityNotes = appendUnique(lr.QualityNotes, "parity mismatch filtering enabled")
			}
			if resource.ExitCode != nil && *resource.ExitCode != 0 {
				lr.QualityNotes = appendUnique(lr.QualityNotes, fmt.Sprintf("container exit code %d", *resource.ExitCode))
			}
		}
		if lr.OOMKilled {
			lr.QualityNotes = appendUnique(lr.QualityNotes, "container OOM-killed")
		}
		lr.Readiness, lr.Expectation = classifyReadiness(lr)
		if attemptedLanguageSet[name] {
			goSamples, cSamples := benchmarkSampleCounts(effectiveByKey, name)
			switch {
			case goSamples > 0 && cSamples == 0:
				lr.Expectation = "Benchmark command selected this language but emitted gotreesitter benchmark samples and no tree-sitter-c benchmark samples (Go samples but no C samples); treat this as a harness coverage gap until benchmark registration or filtering is fixed."
				lr.Failure = "benchmark command selected language but emitted gotreesitter BenchmarkParityRealCorpusParse samples and no tree-sitter-c samples (Go samples but no C samples)"
			case cSamples > 0 && goSamples == 0:
				lr.Expectation = "Benchmark command selected this language but emitted tree-sitter-c benchmark samples and no gotreesitter benchmark samples (C samples but no Go samples); treat this as a harness coverage gap until benchmark registration or filtering is fixed."
				lr.Failure = "benchmark command selected language but emitted tree-sitter-c BenchmarkParityRealCorpusParse samples and no gotreesitter samples (C samples but no Go samples)"
			case goSamples > 0 && cSamples > 0 && lr.FullRatio == 0 && lr.EditRatio == 0 && lr.NoEditRatio == 0:
				goSuites := strings.Join(suitesWithSamples(effectiveByKey, name, "gotreesitter"), ", ")
				cSuites := strings.Join(suitesWithSamples(effectiveByKey, name, "tree-sitter-c"), ", ")
				lr.Expectation = "Benchmark command selected this language and emitted gotreesitter and tree-sitter-c benchmark samples, but no suite has both; treat this as a harness coverage gap until benchmark registration or filtering is fixed."
				lr.Failure = fmt.Sprintf("no suite has both Go and C samples: Go has %s, C has %s", goSuites, cSuites)
			case goSamples == 0 && cSamples == 0:
				failure, hasFailure := firstFailureByLanguage[name]
				switch {
				case !hasFailure:
					lr.Expectation = "Benchmark command selected this language but emitted no full, single-byte edit, or no-edit benchmark samples and no parity failure; treat this as a harness coverage gap until benchmark registration or filtering is fixed."
					lr.Failure = "benchmark command selected language but emitted no BenchmarkParityRealCorpusParse samples or parity failure"
				case failure.Kind == readinessParityBlocked:
					lr.Expectation = "The selected language produced no benchmark samples because strict parity failed. See the failure detail and source."
					lr.Failure = "benchmark command selected language but emitted no BenchmarkParityRealCorpusParse samples because strict parity failed"
				}
				// Any other recorded failure replaces the report below.
			}
		}
		if failure, ok := firstFailureByLanguage[name]; ok && failureShouldOverrideLanguageReport(failure, lr) {
			var failureExpectation string
			lr.Readiness, failureExpectation = classifyFailure(failure)
			failureSummary := formatFailureSummary(failure)
			if lr.Failure != "" {
				// A coverage-gap message is already recorded; append the
				// failure instead of overwriting it.
				lr.Failure += "; " + failureSummary
				if failureExpectation != "" && !strings.Contains(lr.Expectation, failureExpectation) {
					lr.Expectation += " " + failureExpectation
				}
			} else {
				lr.Expectation = failureExpectation
				lr.Failure = failureSummary
			}
			lr.FailureSource = failure.Source
		}
		lr = applyBenchRunReadinessOverrides(lr, analysis, resourcesByLanguage[name])
		if lr.Readiness == readinessBenchmarkRunAborted && len(analysis.explicitAbortReasons) > 0 && len(analysis.qualifyingRuns) > 0 {
			lr.QualityNotes = appendUnique(lr.QualityNotes, fmt.Sprintf("%d aborted run(s) block the verdict; ratios come from the completed run(s) and are diagnostic only", len(analysis.explicitAbortReasons)))
		}
		for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
			if metrics := medianMetrics(effectiveByKey, suite, name, "gotreesitter"); len(metrics) > 0 {
				lr.GoSuiteMetrics[suite] = metrics
			}
			if metrics := medianMetrics(effectiveByKey, suite, name, "tree-sitter-c"); len(metrics) > 0 {
				lr.CSuiteMetrics[suite] = metrics
			}
		}
		lr.TopAttribution = topAttribution(lr.GoSuiteMetrics, 6)
		reports = append(reports, lr)
	}
	sort.Slice(reports, func(i, j int) bool {
		if failureRank(reports[i].Readiness) != failureRank(reports[j].Readiness) {
			return failureRank(reports[i].Readiness) < failureRank(reports[j].Readiness)
		}
		if reports[i].Readiness == readinessParityBlocked && reports[j].Readiness != readinessParityBlocked {
			return true
		}
		if reports[i].Readiness != readinessParityBlocked && reports[j].Readiness == readinessParityBlocked {
			return false
		}
		if reports[i].WorstRatio != reports[j].WorstRatio {
			return reports[i].WorstRatio > reports[j].WorstRatio
		}
		return reports[i].Language < reports[j].Language
	})
	return reports
}

func languageQuality(byKey map[key]benchmarkSummary, language string) (minSamples int, maxRelStdDev, maxRelMedianAbsDev float64, notes []string) {
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		for _, backend := range []string{"gotreesitter", "tree-sitter-c"} {
			summary, ok := byKey[key{suite: suite, language: language, backend: backend}]
			if !ok {
				notes = append(notes, fmt.Sprintf("missing %s/%s", suite, backend))
				continue
			}
			nsOp, ok := summary.Metrics["ns/op"]
			if !ok {
				notes = append(notes, fmt.Sprintf("missing %s/%s ns/op", suite, backend))
				continue
			}
			if minSamples == 0 || nsOp.Samples < minSamples {
				minSamples = nsOp.Samples
			}
			if nsOp.RelStdDev > maxRelStdDev {
				maxRelStdDev = nsOp.RelStdDev
			}
			if nsOp.RelMedianAbsDev > maxRelMedianAbsDev {
				maxRelMedianAbsDev = nsOp.RelMedianAbsDev
			}
		}
	}
	if minSamples > 0 && minSamples < 3 {
		notes = append(notes, fmt.Sprintf("low sample count n=%d", minSamples))
	}
	if maxRelStdDev > 0.05 {
		notes = append(notes, fmt.Sprintf("ns/op rel stddev %.1f%%", maxRelStdDev*100))
	}
	if maxRelMedianAbsDev > 0.03 {
		notes = append(notes, fmt.Sprintf("ns/op rel MAD %.1f%%", maxRelMedianAbsDev*100))
	}
	return minSamples, maxRelStdDev, maxRelMedianAbsDev, notes
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func failureShouldOverrideLanguageReport(failure failureSummary, lr languageReport) bool {
	if failure.Kind == readinessBenchmarkRunAborted {
		return true
	}
	if failure.Kind == readinessParityBlocked {
		if languageReportHasCompleteMeasurements(lr) &&
			strings.Contains(failure.Detail, "single-byte edit parity failed: candidate=") {
			return false
		}
		return true
	}
	return !languageReportHasCompleteMeasurements(lr)
}

func languageReportHasCompleteMeasurements(lr languageReport) bool {
	return lr.FullRatio > 0 && lr.EditRatio > 0 && lr.NoEditRatio > 0
}

func formatFailureSummary(failure failureSummary) string {
	file := strings.TrimSpace(failure.File)
	detail := strings.TrimSpace(failure.Detail)
	switch {
	case file == "":
		return detail
	case detail == "":
		return file
	default:
		return file + ": " + detail
	}
}

func failureRank(readiness string) int {
	switch readiness {
	case readinessParityBlocked:
		return 0
	case readinessBenchmarkRunAborted:
		return 1
	case readinessCorpusUnavailable:
		return 2
	default:
		return 3
	}
}

func failurePrecedence(failure failureSummary) int {
	switch failure.Kind {
	case readinessParityBlocked:
		switch {
		case strings.Contains(failure.Detail, "strict parity filtered files"):
			return 0
		case strings.Contains(failure.Detail, "selected no parity-clean files"):
			return 0
		case strings.Contains(failure.Detail, "single-byte edit parity failed: candidate="):
			return 2
		default:
			return 1
		}
	case readinessCorpusUnavailable:
		return 3
	case readinessBenchmarkRunAborted:
		return 4
	case readinessIncompleteMeasurement:
		if strings.Contains(failure.Detail, "candidate=") {
			return 5
		}
		if strings.TrimSpace(failure.File) != "" {
			return 6
		}
		return 7
	default:
		return 8
	}
}

func classifyFailure(failure failureSummary) (string, string) {
	switch failure.Kind {
	case readinessCorpusUnavailable:
		return readinessCorpusUnavailable,
			"No source files matched the lock-backed corpus filter; do not infer parser readiness until a usable public corpus is selected for this language."
	case readinessBenchmarkRunAborted:
		return readinessBenchmarkRunAborted,
			"The benchmark run ended before the full measurement set completed; treat any partial metrics as diagnostic only."
	case readinessIncompleteMeasurement:
		return readinessIncompleteMeasurement,
			fmt.Sprintf("The single-byte edit benchmark lane was selected but skipped: %s; full/no-edit metrics remain usable, but edit readiness is unknown.", formatFailureSummary(failure))
	default:
		if strings.Contains(failure.Detail, "single-byte edit parity failed") {
			return readinessParityBlocked,
				"Single-byte incremental parity failed during edit-candidate verification; do not infer incremental edit performance readiness until incremental parity matches fresh parse on the real corpus."
		}
		return readinessParityBlocked,
			"Strict fresh parity failed before or during benchmarking; do not infer performance readiness until parity is fixed or a parity-clean corpus subset is selected."
	}
}

func classifyReadiness(lr languageReport) (string, string) {
	var missing []string
	if lr.FullRatio <= 0 {
		missing = append(missing, "full")
	}
	if lr.EditRatio <= 0 {
		missing = append(missing, "single-byte edit")
	}
	if lr.NoEditRatio <= 0 {
		missing = append(missing, "no-edit incremental")
	}
	if len(missing) > 0 {
		return readinessIncompleteMeasurement,
			fmt.Sprintf("Missing %s benchmark data; do not infer readiness from this report.", strings.Join(missing, ", "))
	}

	fullOK := lr.FullRatio <= fullParseTargetRatio
	incrementalOK := lr.EditRatio <= incrementalTargetRatio && lr.NoEditRatio <= incrementalTargetRatio
	switch {
	case fullOK && incrementalOK:
		return readinessMeetsTargets,
			"Full parse is at or faster than C and both incremental lanes are at or faster than C in the real-corpus measurement(s)."
	case !fullOK && !incrementalOK:
		return readinessNeedsFullAndIncrWork,
			"Full parse is slower than C and at least one incremental lane is slower than C in the real-corpus measurement(s)."
	case !fullOK:
		return readinessNeedsFullParseWork,
			"Incremental lanes meet target, but full parse is slower than C in the real-corpus measurement(s)."
	default:
		return readinessNeedsIncrementalWork,
			"Full parse meets target, but at least one incremental lane is slower than C in the real-corpus measurement(s)."
	}
}

func medianMetric(byKey map[key]benchmarkSummary, suite, language, backend, metric string) float64 {
	s, ok := byKey[key{suite: suite, language: language, backend: backend}]
	if !ok {
		return 0
	}
	m, ok := s.Metrics[metric]
	if !ok {
		return 0
	}
	return m.Median
}

func medianMetrics(byKey map[key]benchmarkSummary, suite, language, backend string) map[string]float64 {
	s, ok := byKey[key{suite: suite, language: language, backend: backend}]
	if !ok {
		return nil
	}
	out := make(map[string]float64, len(s.Metrics))
	for name, m := range s.Metrics {
		out[name] = m.Median
	}
	return out
}

func ratio(goNanos, cNanos float64) float64 {
	if goNanos <= 0 || cNanos <= 0 {
		return 0
	}
	return goNanos / cNanos
}

func maxFloat(values ...float64) float64 {
	maxValue := 0.0
	for _, value := range values {
		if value > maxValue {
			maxValue = value
		}
	}
	return maxValue
}

func topAttribution(suiteMetrics map[string]map[string]float64, limit int) []attributionBucket {
	names := []string{
		"parse_wall_ns/op",
		"reparse_ns/op",
		"reuse_ns/op",
		"unattributed_ns/op",
		"parser_loop_ns/op",
		"parser_accounted_ns/op",
		"parser_unattributed_ns/op",
		"token_next_ns/op",
		"action_dispatch_ns/op",
		"action_apply_ns/op",
		"action_lookup_ns/op",
		"glr_merge_ns/op",
		"glr_cull_ns/op",
		"result_accounted_ns/op",
		"result_select_ns/op",
		"result_tree_build_ns/op",
		"result_finalize_root_ns/op",
		"result_compatibility_ns/op",
		"result_parent_link_ns/op",
		"normalization_ns/op",
	}
	var buckets []attributionBucket
	for suite, metrics := range suiteMetrics {
		for _, name := range names {
			value := metrics[name]
			if value <= 0 {
				continue
			}
			buckets = append(buckets, attributionBucket{Suite: suite, Name: name, Value: value})
		}
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Value != buckets[j].Value {
			return buckets[i].Value > buckets[j].Value
		}
		if buckets[i].Suite != buckets[j].Suite {
			return buckets[i].Suite < buckets[j].Suite
		}
		return buckets[i].Name < buckets[j].Name
	})
	if len(buckets) > limit {
		buckets = buckets[:limit]
	}
	return buckets
}

func writeJSON(path string, r report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func writeMarkdown(path string, r report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Real Corpus Bench Report\n\n")
	fmt.Fprintf(&b, "Generated: `%s`\n\n", r.GeneratedAt)
	fmt.Fprintf(&b, "Samples: `%d`\n\n", r.Samples)
	fmt.Fprintf(&b, "Targets: full parse <= `%.1fx` C, single-byte edit <= `%.1fx` C, no-edit incremental <= `%.1fx` C.\n\n",
		fullParseTargetRatio, incrementalTargetRatio, incrementalTargetRatio)
	fmt.Fprintf(&b, "| Language | Readiness | Full Go | Full C | Full xC | Edit Go | Edit C | Edit xC | No-edit Go | No-edit C | No-edit xC | Max RSS | Quality | Top attribution | Failure |\n")
	fmt.Fprintf(&b, "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---|---|\n")
	for _, lr := range r.Languages {
		fmt.Fprintf(
			&b,
			"| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
			lr.Language,
			lr.Readiness,
			formatNanos(lr.FullGoNanos),
			formatNanos(lr.FullCNanos),
			formatRatio(lr.FullRatio),
			formatNanos(lr.EditGoNanos),
			formatNanos(lr.EditCNanos),
			formatRatio(lr.EditRatio),
			formatNanos(lr.NoEditGoNanos),
			formatNanos(lr.NoEditCNanos),
			formatRatio(lr.NoEditRatio),
			formatRSSKB(lr.MaxRSSKB),
			formatQuality(lr),
			formatAttribution(lr.TopAttribution),
			formatFailure(lr.Failure),
		)
	}
	if len(r.Benchmarks) > 0 {
		fmt.Fprintf(&b, "\n## Benchmark Metrics\n\n")
		fmt.Fprintf(&b, "| Language | Suite | Backend | Samples | ns/op | B/op | allocs/op | MB/s | Other medians |\n")
		fmt.Fprintf(&b, "|---|---|---|---:|---:|---:|---:|---:|---|\n")
		for _, summary := range r.Benchmarks {
			fmt.Fprintf(
				&b,
				"| %s | %s | %s | %d | %s | %s | %s | %s | %s |\n",
				summary.Language,
				summary.Suite,
				summary.Backend,
				metricSampleCount(summary.Metrics),
				formatMetric(summary.Metrics, "ns/op"),
				formatMetric(summary.Metrics, "B/op"),
				formatMetric(summary.Metrics, "allocs/op"),
				formatMetric(summary.Metrics, "MB/s"),
				formatOtherMetrics(summary.Metrics),
			)
		}
	}
	fmt.Fprintf(&b, "\n## Inputs\n\n")
	for _, input := range r.Inputs {
		fmt.Fprintf(&b, "- `%s`\n", input)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func formatNanos(v float64) string {
	if v <= 0 {
		return ""
	}
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.3fs", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.3fms", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.3fus", v/1e3)
	default:
		return fmt.Sprintf("%.0fns", v)
	}
}

func metricSampleCount(metrics map[string]metricSummary) int {
	maxSamples := 0
	for _, summary := range metrics {
		if summary.Samples > maxSamples {
			maxSamples = summary.Samples
		}
	}
	return maxSamples
}

func formatMetric(metrics map[string]metricSummary, name string) string {
	summary, ok := metrics[name]
	if !ok {
		return ""
	}
	switch name {
	case "ns/op":
		return formatNanos(summary.Median)
	case "B/op", "allocs/op":
		return fmt.Sprintf("%.0f", summary.Median)
	case "MB/s":
		return fmt.Sprintf("%.2f", summary.Median)
	default:
		return formatNumber(summary.Median)
	}
}

func formatOtherMetrics(metrics map[string]metricSummary) string {
	standard := map[string]bool{
		"ns/op":     true,
		"B/op":      true,
		"allocs/op": true,
		"MB/s":      true,
	}
	names := make([]string, 0, len(metrics))
	for name := range metrics {
		if !standard[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%s", name, formatNumber(metrics[name].Median)))
	}
	return strings.Join(parts, "<br>")
}

func formatNumber(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.3f", v)
}

func formatRatio(v float64) string {
	if v <= 0 {
		return ""
	}
	return fmt.Sprintf("%.2fx", v)
}

func formatRSSKB(kb int64) string {
	if kb <= 0 {
		return ""
	}
	const mib = 1024
	const gib = 1024 * mib
	if kb >= gib {
		return fmt.Sprintf("%.2fGiB", float64(kb)/float64(gib))
	}
	if kb >= mib {
		return fmt.Sprintf("%.1fMiB", float64(kb)/float64(mib))
	}
	return fmt.Sprintf("%dKiB", kb)
}

func formatQuality(lr languageReport) string {
	parts := make([]string, 0, 3+len(lr.QualityNotes))
	if lr.MinNSOpSamples > 0 {
		parts = append(parts, fmt.Sprintf("n>=%d", lr.MinNSOpSamples))
	}
	if lr.MaxNSOpRelStdDev > 0 {
		parts = append(parts, fmt.Sprintf("max RSD %.1f%%", lr.MaxNSOpRelStdDev*100))
	}
	if lr.MaxNSOpRelMedianAbsDev > 0 {
		parts = append(parts, fmt.Sprintf("max MAD %.1f%%", lr.MaxNSOpRelMedianAbsDev*100))
	}
	parts = append(parts, lr.QualityNotes...)
	return strings.Join(parts, "<br>")
}

func formatAttribution(buckets []attributionBucket) string {
	if len(buckets) == 0 {
		return ""
	}
	parts := make([]string, 0, len(buckets))
	for _, bucket := range buckets {
		parts = append(parts, fmt.Sprintf("%s/%s=%s", bucket.Suite, bucket.Name, formatNanos(bucket.Value)))
	}
	return strings.Join(parts, "<br>")
}

func formatFailure(failure string) string {
	if strings.TrimSpace(failure) == "" {
		return ""
	}
	failure = strings.ReplaceAll(failure, "\n", " ")
	if len(failure) > 160 {
		failure = failure[:157] + "..."
	}
	return failure
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}
