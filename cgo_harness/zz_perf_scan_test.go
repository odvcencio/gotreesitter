//go:build cgo && treesitter_c_parity && treesitter_c_perfscan

package cgoharness

// Per-language Go-vs-C real-corpus timing scan ("perf scan").
//
// Produces a machine-readable JSON scoreboard plus a human markdown summary
// under cgo_harness/perf_scan/out/, measuring for every language with a C
// reference grammar (grammars/languages.lock via ParityCLanguage) and local
// corpus files:
//
//   - full     fresh full-parse wall time, Go vs C, median of N reps
// The authoritative lane measures materialized fresh full parses only. Legacy
// no-edit and edit axes remain available for diagnostics, but the reducer will
// not certify them as publication evidence.
//
// Cliff containment: every parse attempt runs under a per-file budget
// (Go: Parser.SetTimeoutMicros -> ParseStoppedEarly; C: SetTimeoutMicros ->
// nil tree), and every language runs in its own subprocess with a hard
// wall-clock kill, so one pathological file or grammar cannot hang or crash
// the sweep. Structured parser, wall, RSS, OOM/kill, and signal stops retain
// active-attempt attribution. In hard-gate mode they fail closed instead of
// being hidden behind language aggregates.
//
// C timings here come from the in-process cgo binding. Since runtime 0.27.1
// the binding enforces the budget with the upstream progress callback, which
// crosses from C into Go about every 100 parser operations and calls
// time.Now() each time. Cgo-binding C wall times therefore include that
// overhead and are not authoritative C timings. Static-C timings from the
// pure C drivers use a C callback and do not carry it.
//
// Build/run discipline mirrors the parity suites: requires the build tags
// "treesitter_c_parity treesitter_c_perfscan", the container-or-
// GTS_PARITY_ALLOW_HOST=1 TestMain guard, and the GTS_PERF_SCAN=1 env gate,
// so it never burdens normal builds or the fast PR lane. The authenticated
// fleet gate runs on its dedicated runner once that infrastructure is
// provisioned.
//
// Usage (from cgo_harness/):
//
//	GOWORK=off GTS_PARITY_ALLOW_HOST=1 GTS_PERF_SCAN=1 GTS_PERF_SCAN_HARD_GATE=0 \
//	  go test -tags "treesitter_c_parity treesitter_c_perfscan" \
//	  -run '^TestPerfScanSweep$' -v -timeout 0 .
//
// See perf_scan/README.md for the full knob reference.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const (
	perfScanSchema = "gts-perf-scan/v2"

	perfScanEnvGate           = "GTS_PERF_SCAN"
	perfScanEnvLang           = "GTS_PERF_SCAN_LANG"
	perfScanEnvLangs          = "GTS_PERF_SCAN_LANGS"
	perfScanEnvOut            = "GTS_PERF_SCAN_OUT"
	perfScanEnvCorpusRoot     = "GTS_PERF_SCAN_CORPUS_ROOT"
	perfScanEnvReps           = "GTS_PERF_SCAN_REPS"
	perfScanEnvWarmup         = "GTS_PERF_SCAN_WARMUP"
	perfScanEnvFileBudget     = "GTS_PERF_SCAN_FILE_BUDGET_MS"
	perfScanEnvLangTimeout    = "GTS_PERF_SCAN_LANG_TIMEOUT_MS"
	perfScanEnvMaxFiles       = "GTS_PERF_SCAN_MAX_FILES"
	perfScanEnvMinBytes       = "GTS_PERF_SCAN_MIN_FILE_BYTES"
	perfScanEnvMaxBytes       = "GTS_PERF_SCAN_MAX_FILE_BYTES"
	perfScanEnvExclude        = "GTS_PERF_SCAN_EXCLUDE_PATHS"
	perfScanEnvOrder          = "GTS_PERF_SCAN_ORDER"
	perfScanEnvAxes           = "GTS_PERF_SCAN_AXES"
	perfScanEnvContended      = "GTS_PERF_SCAN_CONTENDED"
	perfScanEnvInProcess      = "GTS_PERF_SCAN_INPROCESS"
	perfScanEnvChildRunID     = "GTS_PERF_SCAN_CHILD_RUN_ID"
	perfScanEnvChildCfgDigest = "GTS_PERF_SCAN_CHILD_CONFIG_DIGEST"
	perfScanEnvEditCands      = "GTS_PERF_SCAN_EDIT_CANDIDATES"
	perfScanEnvChildRSSMB     = "GTS_PERF_SCAN_CHILD_RSS_LIMIT_MB"
	perfScanEnvCgoRSSMB       = "GTS_PERF_SCAN_CGO_ADMISSION_RSS_LIMIT_MB"
	perfScanEnvCgoResult      = "GTS_PERF_SCAN_CGO_ADMISSION_RESULT"
	perfScanEnvCgoGrammarSO   = "GTS_PERF_SCAN_CGO_ADMISSION_GRAMMAR_SO"
	perfScanEnvCgoGrammarID   = "GTS_PERF_SCAN_CGO_ADMISSION_GRAMMAR_SHA256"
	perfScanEnvRSSFixture     = "GTS_PERF_SCAN_RSS_FIXTURE"
	perfScanEnvHardGate       = "GTS_PERF_SCAN_HARD_GATE"
	perfScanEnvRequireFleet   = "GTS_PERF_SCAN_REQUIRE_FLEET"
	perfScanEnvCorpusLock     = "GTS_REAL_CORPUS_BENCH_LOCK"
	perfScanEnvRevision       = "GTS_PERF_SCAN_GIT_REVISION"
	perfScanEnvGitClean       = "GTS_PERF_SCAN_GIT_CLEAN"

	perfScanExecutionSubprocess = "subprocess"
	perfScanExecutionInProcess  = "in_process"

	perfScanAxisFull   = "full"
	perfScanAxisNoEdit = "noedit"
	perfScanAxisEdit   = "edit"

	perfScanBucketLePoint1 = "<=0.10x"
	perfScanBucketLe12     = "<=1.2x"
	perfScanBucketLe2      = "<=2x"
	perfScanBucketGt2      = ">2x"
	perfScanBucketCliff    = "cliff>10x"
	perfScanBucketNoData   = "n/a"

	perfScanStatusOK      = "ok"
	perfScanStatusRunning = "running"

	perfScanClassClean   = "clean"
	perfScanClassError   = "error"
	perfScanClassStopped = "stopped"

	perfScanGatePass = "pass"
	perfScanGateFail = "fail"

	perfScanHardFullRatio            = 10.0
	perfScanFastFullRatio            = 0.10
	perfScanDefaultCgoAdmissionRSSMB = 4096

	perfScanStopParserTimeout = "parser_timeout"
	perfScanStopParserBudget  = "parser_budget"
	perfScanStopParserStopped = "parser_stopped"
	perfScanStopCTimeout      = "c_timeout"
	perfScanStopWallTimeout   = "wall_timeout"
	perfScanStopRSSLimit      = "rss_limit"
	perfScanStopOOMOrKill     = "oom_or_kill"
	perfScanStopProcessSignal = "process_signal"

	perfScanCgoAdmissionSchema = "gts-cgo-oracle-admission/v1"
	perfScanCgoAdmissionOK     = "ok"
	perfScanCgoAdmissionRun    = "running"
	perfScanCgoPhaseRead       = "read_source"
	perfScanCgoPhaseParse      = "parse"
	perfScanCgoPhaseDigest     = "digest"
	perfScanCgoPhaseComplete   = "complete"
)

type perfScanConfig struct {
	CorpusRoot          string   `json:"corpus_root"`
	Reps                int      `json:"reps"`
	Warmup              int      `json:"warmup"`
	FileBudgetMS        int      `json:"file_budget_ms"`
	LangTimeoutMS       int      `json:"lang_timeout_ms"`
	MaxFiles            int      `json:"max_files"`
	MinFileBytes        int      `json:"min_file_bytes"`
	MaxFileBytes        int      `json:"max_file_bytes"`
	ExcludePaths        []string `json:"exclude_paths,omitempty"`
	Order               string   `json:"order"`
	Axes                []string `json:"axes"`
	Contended           bool     `json:"contended"`
	ContendedNote       string   `json:"contended_note,omitempty"`
	ChildRSSMB          int      `json:"child_rss_limit_mb,omitempty"`
	CgoAdmissionRSSMB   int      `json:"cgo_admission_rss_limit_mb,omitempty"`
	StaticCTimingMode   string   `json:"static_c_timing_mode,omitempty"`
	ExecutionMode       string   `json:"execution_mode,omitempty"`
	HardGate            bool     `json:"hard_gate"`
	RequireFleet        bool     `json:"require_fleet"`
	CorpusLock          string   `json:"corpus_lock,omitempty"`
	CorpusLockSHA256    string   `json:"corpus_lock_sha256,omitempty"`
	CorpusLockLanguages int      `json:"corpus_lock_languages,omitempty"`
	Languages           []string `json:"languages,omitempty"`
}

type perfScanHost struct {
	Hostname     string `json:"hostname"`
	GOOS         string `json:"goos"`
	GOARCH       string `json:"goarch"`
	NumCPU       int    `json:"num_cpu"`
	GOMAXPROCS   int    `json:"gomaxprocs"`
	GoVersion    string `json:"go_version"`
	LoadavgStart string `json:"loadavg_start,omitempty"`
	LoadavgEnd   string `json:"loadavg_end,omitempty"`
}

type perfScanFileAxis struct {
	Status            string        `json:"status"`
	Detail            string        `json:"detail,omitempty"`
	GoMedianNs        int64         `json:"go_median_ns,omitempty"`
	CMedianNs         int64         `json:"c_median_ns,omitempty"`
	GoMinNs           int64         `json:"go_min_ns,omitempty"`
	GoMaxNs           int64         `json:"go_max_ns,omitempty"`
	CMinNs            int64         `json:"c_min_ns,omitempty"`
	CMaxNs            int64         `json:"c_max_ns,omitempty"`
	Ratio             float64       `json:"ratio,omitempty"`
	RatioIsLowerBound bool          `json:"ratio_is_lower_bound,omitempty"`
	Verdict           string        `json:"verdict,omitempty"`
	Stop              *perfScanStop `json:"stop,omitempty"`
}

type perfScanStop struct {
	Class          string `json:"class"`
	Reason         string `json:"reason,omitempty"`
	Implementation string `json:"implementation,omitempty"`
	Phase          string `json:"phase,omitempty"`
	Attempt        int    `json:"attempt,omitempty"`
	Detail         string `json:"detail,omitempty"`
}

type perfScanCgoAdmissionResult struct {
	Schema           string `json:"schema"`
	Status           string `json:"status"`
	Phase            string `json:"phase"`
	SourceSHA256     string `json:"source_sha256,omitempty"`
	ParityDeepSHA256 string `json:"parity_deep_sha256,omitempty"`
	Detail           string `json:"detail,omitempty"`
}

type perfScanFile struct {
	Path             string                       `json:"path"`
	Bytes            int                          `json:"bytes"`
	MeasurementOrder string                       `json:"measurement_order,omitempty"`
	OracleAdmission  *perfScanOracleAdmission     `json:"oracle_admission,omitempty"`
	Classification   *perfScanFileClassification  `json:"classification,omitempty"`
	Axes             map[string]*perfScanFileAxis `json:"axes"`
}

// perfScanFileClassification records the untimed Go full-parse corpus-policy
// classification. A clean file completed, spans the source, and has no ERROR
// nodes. Stopped is kept distinct at file level for attribution; language
// summaries include stopped files in the non-clean/error side, matching the
// parse-gap tools' existing Clean=false policy.
type perfScanFileClassification struct {
	Class                       string `json:"class"`
	Reason                      string `json:"reason"`
	GoStatus                    string `json:"go_status"`
	FullSpan                    bool   `json:"full_span"`
	RootHasError                bool   `json:"root_has_error"`
	StoppedEarly                bool   `json:"stopped_early"`
	StopReason                  string `json:"stop_reason,omitempty"`
	RecoveryNodeMemoPeakTier    string `json:"recovery_node_memo_peak_tier,omitempty"`
	RecoveryNodeMemoPeakEntries uint32 `json:"recovery_node_memo_peak_entries,omitempty"`
	RecoveryNodeMemoPeakBytes   uint32 `json:"recovery_node_memo_peak_bytes,omitempty"`
	RecoveryNodeMemoCollisions  uint32 `json:"recovery_node_memo_collisions,omitempty"`
}

type perfScanClassTiming struct {
	Files              int     `json:"files"`
	FilesOK            int     `json:"files_ok"`
	GoTotalNs          int64   `json:"go_total_ns"`
	CTotalNs           int64   `json:"c_total_ns"`
	RatioByTotal       float64 `json:"ratio_by_total,omitempty"`
	RatioMedianOfFiles float64 `json:"ratio_median_of_files,omitempty"`
}

type perfScanCleanErrorSplit struct {
	ClassifiedFiles int                 `json:"classified_files"`
	StoppedFiles    int                 `json:"stopped_files"`
	ErrorShare      float64             `json:"error_share"`
	Clean           perfScanClassTiming `json:"clean"`
	// Error includes every non-clean file. StoppedFiles is the stopped subset;
	// only status=ok rows contribute timings and ratios.
	Error perfScanClassTiming `json:"error"`
}

type perfScanLangAxis struct {
	FilesOK            int     `json:"files_ok"`
	GoTotalNs          int64   `json:"go_total_ns"`
	CTotalNs           int64   `json:"c_total_ns"`
	RatioByTotal       float64 `json:"ratio_by_total,omitempty"`
	RatioMedianOfFiles float64 `json:"ratio_median_of_files,omitempty"`
	Cliffs             int     `json:"cliffs"`
	GoTimeouts         int     `json:"go_timeouts"`
	GoStops            int     `json:"go_stops"`
	Verdict            string  `json:"verdict"`
}

type perfScanLanguage struct {
	Language      string                  `json:"language"`
	ChildRunID    string                  `json:"child_run_id,omitempty"`
	ConfigDigest  string                  `json:"config_digest,omitempty"`
	Status        string                  `json:"status"`
	Detail        string                  `json:"detail,omitempty"`
	Backend       string                  `json:"backend,omitempty"`
	FilesSelected int                     `json:"files_selected"`
	FilesMeasured int                     `json:"files_measured"`
	BytesMeasured int64                   `json:"bytes_measured"`
	ElapsedMS     int64                   `json:"elapsed_ms"`
	PeakRSSBytes  int64                   `json:"peak_rss_bytes,omitempty"`
	Verdict       string                  `json:"verdict"`
	Oracle        *perfScanOracleIdentity `json:"oracle,omitempty"`
	// ActiveFile is the canonical active-measurement signal. The numeric
	// fields are pointers so active zero-byte files still serialize bytes=0.
	ActiveFile       string                       `json:"active_file,omitempty"`
	ActiveFileIndex  *int                         `json:"active_file_index,omitempty"`
	ActiveFileBytes  *int64                       `json:"active_file_bytes,omitempty"`
	ActiveAxis       string                       `json:"active_axis,omitempty"`
	ActiveImpl       string                       `json:"active_impl,omitempty"`
	ActivePhase      string                       `json:"active_phase,omitempty"`
	ActiveAttempt    *int                         `json:"active_attempt,omitempty"`
	Axes             map[string]*perfScanLangAxis `json:"axes,omitempty"`
	FullParseSplit   *perfScanCleanErrorSplit     `json:"full_parse_split,omitempty"`
	Notes            []string                     `json:"notes,omitempty"`
	Files            []*perfScanFile              `json:"files,omitempty"`
	Stop             *perfScanStop                `json:"stop,omitempty"`
	activeFileDetail string
}

type perfScanCorpusCoverage struct {
	LockPath            string   `json:"lock_path,omitempty"`
	LockSHA256          string   `json:"lock_sha256,omitempty"`
	LockLanguages       int      `json:"lock_languages"`
	SelectedLanguages   int      `json:"selected_languages"`
	MissingFromLock     []string `json:"missing_from_lock,omitempty"`
	MissingFromRegistry []string `json:"missing_from_registry,omitempty"`
}

type perfScanGateFinding struct {
	Kind     string        `json:"kind"`
	Language string        `json:"language,omitempty"`
	Path     string        `json:"path,omitempty"`
	Axis     string        `json:"axis,omitempty"`
	Status   string        `json:"status,omitempty"`
	Ratio    float64       `json:"ratio,omitempty"`
	Limit    float64       `json:"limit,omitempty"`
	Stop     *perfScanStop `json:"stop,omitempty"`
	Detail   string        `json:"detail,omitempty"`
}

type perfScanGateReport struct {
	Status             string                `json:"status"`
	MaxFullParseRatio  float64               `json:"max_full_parse_ratio"`
	FastFullParseRatio float64               `json:"fast_full_parse_ratio"`
	FilesExpected      int                   `json:"files_expected"`
	FilesMeasured      int                   `json:"files_measured"`
	FullFilesEvaluated int                   `json:"full_files_evaluated"`
	FastFullFiles      []perfScanGateFinding `json:"fast_full_files,omitempty"`
	Failures           []perfScanGateFinding `json:"failures,omitempty"`
}

type perfScanReductionProvenance struct {
	GitRevision string `json:"git_revision"`
	GitClean    bool   `json:"git_clean"`
}

type perfScanScoreboard struct {
	Schema         string                       `json:"schema"`
	GeneratedAt    string                       `json:"generated_at"`
	GitRevision    string                       `json:"git_revision,omitempty"`
	GitClean       bool                         `json:"git_clean"`
	Host           perfScanHost                 `json:"host"`
	Oracle         *perfScanOracleBoardIdentity `json:"oracle,omitempty"`
	Config         perfScanConfig               `json:"config"`
	Notes          []string                     `json:"notes,omitempty"`
	Summary        map[string]int               `json:"summary_verdicts"`
	Languages      []*perfScanLanguage          `json:"languages"`
	FullParseSplit *perfScanCleanErrorSplit     `json:"full_parse_split,omitempty"`
	Corpus         perfScanCorpusCoverage       `json:"corpus_coverage"`
	Gate           *perfScanGateReport          `json:"hard_gate,omitempty"`
	Reduction      *perfScanReductionProvenance `json:"reduction,omitempty"`
}

func perfScanGateEnabled() bool {
	return parityEnvBool(perfScanEnvGate, false)
}

func perfScanEnvIntDefault(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return def
	}
	return n
}

// perfScanConfigDigest is a stable digest of the measurement configuration
// a child actually ran under. Transient contention state is excluded so a
// loadavg flip between parent and child cannot spuriously invalidate a
// fragment; child run identifiers are row fields, never config fields, so
// they stay outside shard configuration equality.
func perfScanConfigDigest(cfg perfScanConfig) string {
	cfg.Contended = false
	cfg.ContendedNote = ""
	data, err := json.Marshal(cfg)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func perfScanNewChildRunID(lang string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", lang, time.Now().UnixNano(), os.Getpid())))
	return fmt.Sprintf("%d-%x", time.Now().UnixNano(), sum[:8])
}

func perfScanResolveExecutionMode(inProcess bool) string {
	if inProcess {
		return perfScanExecutionInProcess
	}
	return perfScanExecutionSubprocess
}

// perfScanValidateExecutionMode rejects non-isolated execution for hard-gate
// runs before any corpus preparation. In-process execution remains available
// for clearly identified diagnostic (non-hard-gate) runs.
func perfScanValidateExecutionMode(cfg perfScanConfig) error {
	if cfg.HardGate && cfg.ExecutionMode != perfScanExecutionSubprocess {
		return fmt.Errorf("hard-gate perf scan requires isolated subprocess execution, got execution_mode=%q (%s=1 selects in-process diagnostic mode)", cfg.ExecutionMode, perfScanEnvInProcess)
	}
	return nil
}

func perfScanLoadConfig() perfScanConfig {
	requireFleetDefault := strings.TrimSpace(os.Getenv(perfScanEnvLangs)) == ""
	cfg := perfScanConfig{
		CorpusRoot:    perfScanCorpusRoot(),
		Reps:          perfScanEnvIntDefault(perfScanEnvReps, 5),
		Warmup:        perfScanEnvIntDefault(perfScanEnvWarmup, 1),
		FileBudgetMS:  perfScanEnvIntDefault(perfScanEnvFileBudget, 5000),
		LangTimeoutMS: perfScanEnvIntDefault(perfScanEnvLangTimeout, 10*60*1000),
		MaxFiles:      perfScanEnvIntDefault(perfScanEnvMaxFiles, 16),
		MinFileBytes:  perfScanEnvIntDefault(perfScanEnvMinBytes, 0),
		MaxFileBytes:  perfScanEnvIntDefault(perfScanEnvMaxBytes, 4<<20),
		ExcludePaths:  perfScanPathList(os.Getenv(perfScanEnvExclude)),
		Order:         strings.TrimSpace(os.Getenv(perfScanEnvOrder)),
		Axes:          perfScanAxes(),
		ChildRSSMB:    perfScanEnvIntDefault(perfScanEnvChildRSSMB, 0),
		CgoAdmissionRSSMB: perfScanEnvIntDefault(
			perfScanEnvCgoRSSMB,
			perfScanDefaultCgoAdmissionRSSMB,
		),
		HardGate:     parityEnvBool(perfScanEnvHardGate, true),
		RequireFleet: parityEnvBool(perfScanEnvRequireFleet, requireFleetDefault),
		CorpusLock:   strings.TrimSpace(os.Getenv(perfScanEnvCorpusLock)),
		Languages:    perfScanLanguageList(os.Getenv(perfScanEnvLangs)),
	}
	if cfg.Reps < 1 {
		cfg.Reps = 1
	}
	if cfg.Order == "" {
		cfg.Order = "largest"
	}
	cfg.StaticCTimingMode = staticCTimingModeForBudget(time.Duration(cfg.FileBudgetMS) * time.Millisecond)
	cfg.ExecutionMode = perfScanResolveExecutionMode(parityEnvBool(perfScanEnvInProcess, false))
	cfg.Contended, cfg.ContendedNote = perfScanContended()
	return cfg
}

func perfScanLanguageList(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

type perfScanVCSCandidate struct {
	Revision   string
	Known      bool
	CleanKnown bool
	Modified   bool
}

type perfScanRepositoryState struct {
	Revision string
	Clean    bool
}

func perfScanRepositoryProvenance(requireClean bool) (perfScanRepositoryState, error) {
	git, err := perfScanGitCandidate()
	if err != nil {
		return perfScanRepositoryState{}, err
	}
	build := perfScanBuildCandidate()
	return perfScanSelectRepositoryProvenance(
		git,
		build,
		strings.TrimSpace(os.Getenv(perfScanEnvRevision)),
		parityEnvBool(perfScanEnvGitClean, false),
		requireClean,
	)
}

func perfScanGitCandidate() (perfScanVCSCandidate, error) {
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD")
	data, err := cmd.Output()
	if err != nil {
		return perfScanVCSCandidate{}, nil
	}
	revision, err := perfScanNormalizeRevision(string(data))
	if err != nil {
		return perfScanVCSCandidate{}, fmt.Errorf("git HEAD: %w", err)
	}
	status, err := exec.Command("git", "status", "--porcelain=v1", "--untracked-files=all").Output()
	if err != nil {
		return perfScanVCSCandidate{}, fmt.Errorf("inspect git worktree: %w", err)
	}
	return perfScanVCSCandidate{Revision: revision, Known: true, CleanKnown: true, Modified: strings.TrimSpace(string(status)) != ""}, nil
}

func perfScanBuildCandidate() perfScanVCSCandidate {
	var candidate perfScanVCSCandidate
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				candidate.Revision = strings.TrimSpace(setting.Value)
				candidate.Known = candidate.Revision != ""
			case "vcs.modified":
				value := strings.TrimSpace(setting.Value)
				candidate.CleanKnown = strings.EqualFold(value, "true") || strings.EqualFold(value, "false")
				candidate.Modified = strings.EqualFold(value, "true")
			}
		}
	}
	return candidate
}

func perfScanSelectRepositoryProvenance(git, build perfScanVCSCandidate, override string, assertedClean, requireClean bool) (perfScanRepositoryState, error) {
	override = strings.TrimSpace(override)
	validateOverride := func(revision string) error {
		if override == "" {
			return nil
		}
		normalized, err := perfScanNormalizeRevision(override)
		if err != nil {
			return fmt.Errorf("%s: %w", perfScanEnvRevision, err)
		}
		if normalized != revision {
			return fmt.Errorf("%s=%s cannot supersede discovered repository revision %s", perfScanEnvRevision, normalized, revision)
		}
		return nil
	}
	var discoveredRevision string
	clean := true
	for _, source := range []struct {
		name      string
		candidate perfScanVCSCandidate
	}{{"git", git}, {"Go build", build}} {
		if !source.candidate.Known {
			continue
		}
		revision, err := perfScanNormalizeRevision(source.candidate.Revision)
		if err != nil {
			return perfScanRepositoryState{}, fmt.Errorf("%s repository revision: %w", source.name, err)
		}
		if source.candidate.Modified {
			clean = false
			if requireClean {
				return perfScanRepositoryState{}, fmt.Errorf("%s reports a dirty or modified repository; authoritative scoreboards require tracked and untracked cleanliness", source.name)
			}
		}
		if !source.candidate.CleanKnown && !assertedClean {
			clean = false
			if requireClean {
				return perfScanRepositoryState{}, fmt.Errorf("%s does not report repository cleanliness; explicit %s=1 is required", source.name, perfScanEnvGitClean)
			}
		}
		if discoveredRevision == "" {
			discoveredRevision = revision
		} else if discoveredRevision != revision {
			return perfScanRepositoryState{}, fmt.Errorf("Git and Go build repository revisions disagree: %s != %s", discoveredRevision, revision)
		}
	}
	if discoveredRevision != "" {
		if err := validateOverride(discoveredRevision); err != nil {
			return perfScanRepositoryState{}, err
		}
		return perfScanRepositoryState{Revision: discoveredRevision, Clean: clean}, nil
	}
	if override == "" {
		return perfScanRepositoryState{}, fmt.Errorf("determine repository revision (set %s and %s=1 only when git and Go VCS metadata are unavailable)", perfScanEnvRevision, perfScanEnvGitClean)
	}
	revision, err := perfScanNormalizeRevision(override)
	if err != nil {
		return perfScanRepositoryState{}, fmt.Errorf("%s: %w", perfScanEnvRevision, err)
	}
	if !assertedClean && requireClean {
		return perfScanRepositoryState{}, fmt.Errorf("metadata-poor revision override requires explicit %s=1", perfScanEnvGitClean)
	}
	return perfScanRepositoryState{Revision: revision, Clean: assertedClean}, nil
}

func perfScanNormalizeRevision(raw string) (string, error) {
	revision := strings.ToLower(strings.TrimSpace(raw))
	if len(revision) != 40 && len(revision) != 64 {
		return "", fmt.Errorf("repository revision %q must be a full 40- or 64-hex object ID", raw)
	}
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fmt.Errorf("repository revision %q is not hexadecimal: %w", raw, err)
	}
	return revision, nil
}

func perfScanAxes() []string {
	raw := strings.TrimSpace(os.Getenv(perfScanEnvAxes))
	if raw == "" {
		return []string{perfScanAxisFull}
	}
	var axes []string
	for _, part := range strings.Split(raw, ",") {
		axis := strings.ToLower(strings.TrimSpace(part))
		switch axis {
		case perfScanAxisFull, perfScanAxisNoEdit, perfScanAxisEdit:
			axes = append(axes, axis)
		}
	}
	if len(axes) == 0 {
		return []string{perfScanAxisFull}
	}
	return axes
}

func perfScanPathList(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.ReplaceAll(strings.TrimSpace(part), "\\", "/")
		part = strings.TrimPrefix(part, "./")
		part = strings.TrimPrefix(part, "/")
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
	}
	sort.Strings(out)
	return out
}

func perfScanPathExcluded(lang, rel string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	langRel := lang + "/" + rel
	for _, pattern := range patterns {
		if perfScanPathPatternMatches(pattern, rel) || perfScanPathPatternMatches(pattern, langRel) {
			return true
		}
	}
	return false
}

func perfScanPathPatternMatches(pattern, candidate string) bool {
	pattern = strings.ReplaceAll(strings.TrimSpace(pattern), "\\", "/")
	pattern = strings.TrimPrefix(pattern, "./")
	pattern = strings.TrimPrefix(pattern, "/")
	candidate = strings.ReplaceAll(strings.TrimSpace(candidate), "\\", "/")
	candidate = strings.TrimPrefix(candidate, "./")
	candidate = strings.Trim(candidate, "/")
	if pattern == "" {
		return false
	}
	if pattern == candidate {
		return true
	}
	if strings.HasSuffix(pattern, "/") && strings.HasPrefix(candidate, pattern) {
		return true
	}
	if strings.ContainsAny(pattern, "*?[") {
		if ok, err := path.Match(pattern, candidate); err == nil && ok {
			return true
		}
	}
	return false
}

func perfScanCorpusRoot() string {
	if root := strings.TrimSpace(os.Getenv(perfScanEnvCorpusRoot)); root != "" {
		return root
	}
	if root := strings.TrimSpace(os.Getenv("GTS_REAL_CORPUS_BENCH_ROOT")); root != "" {
		return root
	}
	for _, candidate := range []string{
		"corpus_real",
		filepath.Join("cgo_harness", "corpus_real"),
		filepath.Join("..", "cgo_harness", "corpus_real"),
	} {
		if st, err := os.Stat(candidate); err == nil && st.IsDir() {
			return candidate
		}
	}
	return "corpus_real"
}

func perfScanContended() (bool, string) {
	raw := strings.TrimSpace(os.Getenv(perfScanEnvContended))
	if raw != "" {
		return parityEnvBool(perfScanEnvContended, false), "explicit " + perfScanEnvContended + "=" + raw
	}
	load1, ok := perfScanLoadavg1()
	if !ok {
		return false, ""
	}
	threshold := float64(runtime.NumCPU()) / 4
	if threshold < 2 {
		threshold = 2
	}
	if load1 >= threshold {
		return true, fmt.Sprintf("auto-detected: loadavg1=%.2f >= %.2f", load1, threshold)
	}
	return false, ""
}

func perfScanLoadavg1() (float64, bool) {
	raw := perfScanReadLoadavg()
	if raw == "" {
		return 0, false
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func perfScanReadLoadavg() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func perfScanVerdictBucket(ratio float64) string {
	switch {
	case ratio <= 0:
		return perfScanBucketNoData
	case ratio <= perfScanFastFullRatio:
		return perfScanBucketLePoint1
	case ratio <= 1.2:
		return perfScanBucketLe12
	case ratio <= 2:
		return perfScanBucketLe2
	case ratio <= 10:
		return perfScanBucketGt2
	default:
		return perfScanBucketCliff
	}
}

func perfScanMedianNs(samples []int64) int64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]int64(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func perfScanMedianFloat(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func perfScanMinMaxNs(samples []int64) (int64, int64) {
	if len(samples) == 0 {
		return 0, 0
	}
	minV, maxV := samples[0], samples[0]
	for _, s := range samples[1:] {
		if s < minV {
			minV = s
		}
		if s > maxV {
			maxV = s
		}
	}
	return minV, maxV
}

func perfScanPrepareCorpusLock(cfg *perfScanConfig) (map[string]realCorpusBenchmarkLockEntry, perfScanCorpusCoverage, error) {
	coverage := perfScanCorpusCoverage{}
	if cfg == nil {
		return nil, coverage, fmt.Errorf("nil perf scan config")
	}
	lockPath := strings.TrimSpace(cfg.CorpusLock)
	if lockPath == "" {
		if cfg.HardGate {
			return nil, coverage, fmt.Errorf("%s must name the authenticated corpus lock in hard-gate mode", perfScanEnvCorpusLock)
		}
		return nil, coverage, nil
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, coverage, fmt.Errorf("read corpus lock %s: %w", lockPath, err)
	}
	actualDigest := fmt.Sprintf("%x", sha256.Sum256(data))
	if cfg.HardGate {
		expectedDigest, err := perfScanExpectedCorpusLockDigest()
		if err != nil {
			return nil, coverage, err
		}
		if actualDigest != expectedDigest {
			return nil, coverage, fmt.Errorf("corpus lock sha256 %s, want %s from perf_scan/corpus_sources.lock.sha256", actualDigest, expectedDigest)
		}
	}
	entries, err := realCorpusBenchmarkLockEntries(lockPath)
	if err != nil {
		return nil, coverage, fmt.Errorf("parse corpus lock %s: %w", lockPath, err)
	}
	if len(entries) == 0 {
		return nil, coverage, fmt.Errorf("corpus lock %s contains no languages", lockPath)
	}
	cfg.CorpusLockSHA256 = actualDigest
	cfg.CorpusLockLanguages = len(entries)
	coverage.LockPath = lockPath
	coverage.LockSHA256 = actualDigest
	coverage.LockLanguages = len(entries)
	for lang := range entries {
		if _, ok := parityEntriesByName[lang]; !ok {
			coverage.MissingFromRegistry = append(coverage.MissingFromRegistry, lang)
		}
	}
	sort.Strings(coverage.MissingFromRegistry)
	return entries, coverage, nil
}

func perfScanExpectedCorpusLockDigest() (string, error) {
	var lastErr error
	for _, candidate := range []string{
		filepath.Join("perf_scan", "corpus_sources.lock.sha256"),
		filepath.Join("cgo_harness", "perf_scan", "corpus_sources.lock.sha256"),
		filepath.Join("..", "cgo_harness", "perf_scan", "corpus_sources.lock.sha256"),
	} {
		data, err := os.ReadFile(candidate)
		if err != nil {
			lastErr = err
			continue
		}
		fields := strings.Fields(string(data))
		if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
			return "", fmt.Errorf("invalid corpus lock digest file %s", candidate)
		}
		for _, r := range fields[0] {
			if !strings.ContainsRune("0123456789abcdef", r) {
				return "", fmt.Errorf("invalid corpus lock sha256 %q in %s", fields[0], candidate)
			}
		}
		return fields[0], nil
	}
	return "", fmt.Errorf("read perf_scan/corpus_sources.lock.sha256: %w", lastErr)
}

func perfScanFinalizeCorpusCoverage(coverage perfScanCorpusCoverage, entries map[string]realCorpusBenchmarkLockEntry, langs []string) perfScanCorpusCoverage {
	coverage.SelectedLanguages = len(langs)
	for _, lang := range langs {
		if _, ok := entries[lang]; !ok {
			coverage.MissingFromLock = append(coverage.MissingFromLock, lang)
		}
	}
	sort.Strings(coverage.MissingFromLock)
	return coverage
}

func perfScanIsGoStop(stop *perfScanStop) bool {
	return stop != nil && stop.Implementation == "go"
}

func perfScanCanonicalizeGateReport(report perfScanGateReport) perfScanGateReport {
	report.FastFullFiles = append([]perfScanGateFinding(nil), report.FastFullFiles...)
	report.Failures = append([]perfScanGateFinding(nil), report.Failures...)
	sort.Slice(report.FastFullFiles, func(i, j int) bool {
		return perfScanCompareGateFinding(report.FastFullFiles[i], report.FastFullFiles[j]) < 0
	})
	sort.Slice(report.Failures, func(i, j int) bool {
		return perfScanCompareGateFinding(report.Failures[i], report.Failures[j]) < 0
	})
	return report
}

func perfScanCompareGateFinding(a, b perfScanGateFinding) int {
	for _, pair := range [][2]string{
		{a.Kind, b.Kind},
		{a.Language, b.Language},
		{a.Path, b.Path},
		{a.Axis, b.Axis},
		{a.Status, b.Status},
	} {
		if order := cmp.Compare(pair[0], pair[1]); order != 0 {
			return order
		}
	}
	if order := cmp.Compare(a.Ratio, b.Ratio); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Limit, b.Limit); order != 0 {
		return order
	}
	if order := perfScanCompareGateStop(a.Stop, b.Stop); order != 0 {
		return order
	}
	return cmp.Compare(a.Detail, b.Detail)
}

func perfScanCompareGateStop(a, b *perfScanStop) int {
	if a == nil {
		if b == nil {
			return 0
		}
		return -1
	}
	if b == nil {
		return 1
	}
	for _, pair := range [][2]string{
		{a.Class, b.Class},
		{a.Reason, b.Reason},
		{a.Implementation, b.Implementation},
		{a.Phase, b.Phase},
	} {
		if order := cmp.Compare(pair[0], pair[1]); order != 0 {
			return order
		}
	}
	if order := cmp.Compare(a.Attempt, b.Attempt); order != 0 {
		return order
	}
	return cmp.Compare(a.Detail, b.Detail)
}

func perfScanEvaluateHardGate(board *perfScanScoreboard) perfScanGateReport {
	return perfScanEvaluateHardGateForMode(board, perfScanReduceModeCertify)
}

func perfScanEvaluateHardGateWithReportClosures(board *perfScanScoreboard) perfScanGateReport {
	return perfScanEvaluateHardGateForMode(board, perfScanReduceModeReport)
}

func perfScanEvaluateHardGateForMode(board *perfScanScoreboard, mode string) perfScanGateReport {
	report := perfScanGateReport{
		Status:             perfScanGatePass,
		MaxFullParseRatio:  perfScanHardFullRatio,
		FastFullParseRatio: perfScanFastFullRatio,
	}
	addFailure := func(finding perfScanGateFinding) {
		report.Failures = append(report.Failures, finding)
		report.Status = perfScanGateFail
	}
	if board == nil {
		addFailure(perfScanGateFinding{Kind: "coverage", Detail: "nil scoreboard"})
		return perfScanCanonicalizeGateReport(report)
	}
	if len(board.Languages) == 0 {
		addFailure(perfScanGateFinding{Kind: "coverage", Status: "no_evidence", Detail: "scoreboard contains no language rows"})
	}
	if board.Schema == perfScanSchema {
		if err := perfScanValidateOracleEvidenceForMode(board, mode); err != nil {
			addFailure(perfScanGateFinding{Kind: "oracle", Status: "inadmissible", Detail: err.Error()})
		}
		if board.Config.ExecutionMode != perfScanExecutionSubprocess {
			addFailure(perfScanGateFinding{
				Kind:   "execution_mode",
				Status: board.Config.ExecutionMode,
				Detail: fmt.Sprintf("authoritative perf scan requires isolated subprocess execution, got execution_mode=%q", board.Config.ExecutionMode),
			})
		}
	}
	for _, lang := range board.Corpus.MissingFromLock {
		addFailure(perfScanGateFinding{Kind: "coverage", Language: lang, Detail: "language missing from authenticated corpus lock"})
	}
	for _, lang := range board.Corpus.MissingFromRegistry {
		addFailure(perfScanGateFinding{Kind: "coverage", Language: lang, Detail: "locked corpus language missing from grammar registry"})
	}
	if board.Config.RequireFleet && board.Corpus.SelectedLanguages != board.Corpus.LockLanguages {
		addFailure(perfScanGateFinding{
			Kind:   "coverage",
			Status: "fleet_incomplete",
			Detail: fmt.Sprintf("selected %d language(s), authenticated lock contains %d", board.Corpus.SelectedLanguages, board.Corpus.LockLanguages),
		})
	}
	if board.Config.RequireFleet && len(board.Languages) != board.Corpus.SelectedLanguages {
		addFailure(perfScanGateFinding{
			Kind:   "coverage",
			Status: "fleet_incomplete",
			Detail: fmt.Sprintf("scoreboard has %d language row(s), selected %d", len(board.Languages), board.Corpus.SelectedLanguages),
		})
	}
	for _, row := range board.Languages {
		if row == nil {
			addFailure(perfScanGateFinding{Kind: "coverage", Detail: "nil language row"})
			continue
		}
		if row.FilesSelected <= 0 || row.FilesMeasured <= 0 || len(row.Files) <= 0 {
			addFailure(perfScanGateFinding{Kind: "coverage", Language: row.Language, Status: "no_evidence", Detail: "language has no selected and measured file evidence"})
		}
		report.FilesExpected += row.FilesSelected
		report.FilesMeasured += row.FilesMeasured
		if perfScanIsGoStop(row.Stop) {
			addFailure(perfScanGateFinding{
				Kind:     "go_stop",
				Language: row.Language,
				Path:     row.ActiveFile,
				Axis:     row.ActiveAxis,
				Status:   row.Status,
				Stop:     row.Stop,
				Detail:   row.Detail,
			})
		}
		if row.Status != perfScanStatusOK && !perfScanIsGoStop(row.Stop) {
			addFailure(perfScanGateFinding{Kind: "coverage", Language: row.Language, Path: row.ActiveFile, Axis: row.ActiveAxis, Status: row.Status, Stop: row.Stop, Detail: row.Detail})
		}
		if row.FilesMeasured != row.FilesSelected || len(row.Files) != row.FilesSelected {
			addFailure(perfScanGateFinding{
				Kind:     "coverage",
				Language: row.Language,
				Status:   "files_incomplete",
				Detail:   fmt.Sprintf("measured=%d rows=%d selected=%d", row.FilesMeasured, len(row.Files), row.FilesSelected),
			})
		}
		for _, file := range row.Files {
			if file == nil {
				addFailure(perfScanGateFinding{Kind: "coverage", Language: row.Language, Detail: "nil file row"})
				continue
			}
			for axis, result := range file.Axes {
				if result != nil && perfScanIsGoStop(result.Stop) {
					addFailure(perfScanGateFinding{Kind: "go_stop", Language: row.Language, Path: file.Path, Axis: axis, Status: result.Status, Stop: result.Stop, Detail: result.Detail})
				}
			}
			full := file.Axes[perfScanAxisFull]
			if full == nil {
				addFailure(perfScanGateFinding{Kind: "coverage", Language: row.Language, Path: file.Path, Axis: perfScanAxisFull, Status: "missing", Detail: "full-parse axis missing"})
				continue
			}
			if full.Status != perfScanStatusOK || full.GoMedianNs <= 0 || full.CMedianNs <= 0 {
				if !perfScanIsGoStop(full.Stop) {
					addFailure(perfScanGateFinding{Kind: "coverage", Language: row.Language, Path: file.Path, Axis: perfScanAxisFull, Status: full.Status, Stop: full.Stop, Detail: "full-parse Go/C ratio was not measured: " + full.Detail})
				}
				continue
			}
			report.FullFilesEvaluated++
			ratio := float64(full.GoMedianNs) / float64(full.CMedianNs)
			finding := perfScanGateFinding{Language: row.Language, Path: file.Path, Axis: perfScanAxisFull, Status: full.Status, Ratio: ratio}
			switch {
			case ratio > perfScanHardFullRatio:
				finding.Kind = "ratio"
				finding.Limit = perfScanHardFullRatio
				finding.Detail = fmt.Sprintf("full-parse Go/C ratio %.4fx exceeds %.1fx", ratio, perfScanHardFullRatio)
				addFailure(finding)
			case ratio <= perfScanFastFullRatio:
				finding.Kind = "fast"
				finding.Limit = perfScanFastFullRatio
				finding.Detail = fmt.Sprintf("full parse is %.2fx faster than C", 1/ratio)
				report.FastFullFiles = append(report.FastFullFiles, finding)
			}
		}
	}
	if report.FullFilesEvaluated == 0 {
		addFailure(perfScanGateFinding{Kind: "coverage", Status: "no_evidence", Detail: "scoreboard contains no evaluated full-parse file ratios"})
	}
	return perfScanCanonicalizeGateReport(report)
}

// ---------------------------------------------------------------------------
// Child: measure one language.
// ---------------------------------------------------------------------------

// TestPerfScanLanguage measures a single language (GTS_PERF_SCAN_LANG) and
// writes a per-language JSON fragment into GTS_PERF_SCAN_OUT/langs/. It is
// normally invoked as a subprocess by TestPerfScanSweep so that a hard hang or
// a native crash in one grammar cannot take down the whole sweep.
func TestPerfScanLanguage(t *testing.T) {
	if !perfScanGateEnabled() {
		t.Skipf("set %s=1 to run the perf scan", perfScanEnvGate)
	}
	lang := strings.TrimSpace(os.Getenv(perfScanEnvLang))
	if lang == "" {
		t.Skipf("set %s to a language name (child mode)", perfScanEnvLang)
	}
	outDir := strings.TrimSpace(os.Getenv(perfScanEnvOut))
	if outDir == "" {
		t.Fatalf("%s must be set in child mode", perfScanEnvOut)
	}
	cfg := perfScanLoadConfig()
	if _, _, err := perfScanPrepareCorpusLock(&cfg); err != nil {
		t.Fatalf("prepare authenticated corpus lock: %v", err)
	}
	childRunID := strings.TrimSpace(os.Getenv(perfScanEnvChildRunID))
	configDigest := perfScanConfigDigest(cfg)
	row := perfScanMeasureLanguage(t, lang, cfg, func(partial *perfScanLanguage) {
		if err := perfScanWriteLangFragmentWithIdentity(outDir, partial, childRunID, configDigest); err != nil {
			t.Logf("write partial fragment: %v", err)
		}
	})
	if err := perfScanWriteLangFragmentWithIdentity(outDir, row, childRunID, configDigest); err != nil {
		t.Fatalf("write language fragment: %v", err)
	}
	t.Logf("perf scan %s: status=%s verdict=%s files=%d/%d elapsed=%dms",
		row.Language, row.Status, row.Verdict, row.FilesMeasured, row.FilesSelected, row.ElapsedMS)
}

// TestPerfScanCgoOracleAdmissionChild materializes one exact-source cgo tree.
// The language subprocess starts this test for each selected file. This
// boundary lets the parent stop pathological C trees without losing prior or
// later Go measurements from the language row.
func TestPerfScanCgoOracleAdmissionChild(t *testing.T) {
	resultPath := strings.TrimSpace(os.Getenv(perfScanEnvCgoResult))
	if resultPath == "" {
		t.Skipf("set %s to run the cgo oracle admission child", perfScanEnvCgoResult)
	}
	lang := strings.TrimSpace(os.Getenv(perfScanEnvLang))
	if lang == "" {
		t.Fatalf("%s must identify the cgo oracle language", perfScanEnvLang)
	}
	budget := time.Duration(perfScanEnvIntDefault(perfScanEnvFileBudget, 5000)) * time.Millisecond
	result := &perfScanCgoAdmissionResult{
		Schema: perfScanCgoAdmissionSchema,
		Status: perfScanCgoAdmissionRun,
		Phase:  perfScanCgoPhaseRead,
	}
	write := func() {
		t.Helper()
		if err := perfScanWriteCgoAdmissionResult(resultPath, result); err != nil {
			t.Fatalf("write cgo oracle admission result: %v", err)
		}
	}
	finish := func(status, detail string) {
		result.Status = status
		result.Detail = detail
		write()
	}
	write()

	src, err := io.ReadAll(os.Stdin)
	if err != nil {
		finish(staticCStatusAdmissionError, fmt.Sprintf("read exact source: %v", err))
		return
	}
	sourceSum := sha256.Sum256(src)
	result.SourceSHA256 = hex.EncodeToString(sourceSum[:])
	result.Phase = perfScanCgoPhaseParse
	write()

	grammarSO := strings.TrimSpace(os.Getenv(perfScanEnvCgoGrammarSO))
	grammarSHA := strings.TrimSpace(os.Getenv(perfScanEnvCgoGrammarID))
	if grammarSO == "" || !staticCSHA256Identity(grammarSHA) {
		finish(staticCStatusProtocolError, "cgo parity admission grammar identity is incomplete")
		return
	}
	actualGrammarSHA, err := fileSHA256(grammarSO)
	if err != nil || actualGrammarSHA != grammarSHA {
		finish(staticCStatusProtocolError, fmt.Sprintf(
			"cgo parity admission grammar digest=%q err=%v, want %q", actualGrammarSHA, err, grammarSHA))
		return
	}
	cLang, err := perfScanLoadCgoAdmissionLanguage(lang, grammarSO)
	if err != nil {
		finish(staticCStatusParserError, fmt.Sprintf("load cgo parity language: %v", err))
		return
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(cLang); err != nil {
		finish(staticCStatusParserError, fmt.Sprintf("set cgo parity language: %v", err))
		return
	}
	parser.SetTimeoutMicros(uint64(budget.Microseconds()))
	tree := parser.Parse(src, nil)
	if tree == nil {
		finish(staticCStatusParserTimeout, fmt.Sprintf("cgo parity admission parse exceeded file budget %s", budget))
		return
	}
	defer tree.Close()
	if !isCompleteRealCorpusCTree(tree, src) {
		finish(staticCStatusIncomplete, "cgo parity admission produced an incomplete tree")
		return
	}

	result.Phase = perfScanCgoPhaseDigest
	write()
	digest, err := cOracleDeepDigestWithin(tree, budget)
	if err != nil {
		if errors.Is(err, errCOracleDeepDigestTimeout) {
			finish(staticCStatusDigestTimeout, fmt.Sprintf("cgo parity deep digest exceeded independent wall budget %s", budget))
			return
		}
		finish(staticCStatusDigestError, fmt.Sprintf("cgo parity deep digest: %v", err))
		return
	}
	result.Status = perfScanCgoAdmissionOK
	result.Phase = perfScanCgoPhaseComplete
	result.ParityDeepSHA256 = digest
	result.Detail = ""
	write()
}

func perfScanLoadCgoAdmissionLanguage(lang, grammarSO string) (*sitter.Language, error) {
	lockPath, err := findParityLockPath()
	if err != nil {
		return nil, err
	}
	lock, err := loadParityLock(lockPath)
	if err != nil {
		return nil, err
	}
	entry, ok := lock[lang]
	if !ok {
		return nil, fmt.Errorf("parity lock has no entry for %q", lang)
	}
	ref, err := loadParitySharedLanguageAny(grammarSO, parityLanguageSymbols(entry))
	if err != nil {
		return nil, err
	}
	return ref.lang, nil
}

func perfScanWriteCgoAdmissionResult(path string, result *perfScanCgoAdmissionResult) error {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func perfScanReadCgoAdmissionResult(path string) (*perfScanCgoAdmissionResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var result perfScanCgoAdmissionResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func perfScanLangFragmentPath(outDir, lang, runID string) string {
	if runID == "" {
		return filepath.Join(outDir, "langs", paritySafeName(lang)+".json")
	}
	return filepath.Join(outDir, "langs", paritySafeName(lang)+"."+runID+".json")
}

func perfScanWriteLangFragment(outDir string, row *perfScanLanguage) error {
	return perfScanWriteLangFragmentWithIdentity(
		outDir, row,
		strings.TrimSpace(os.Getenv(perfScanEnvChildRunID)),
		strings.TrimSpace(os.Getenv(perfScanEnvChildCfgDigest)),
	)
}

// perfScanWriteLangFragmentWithIdentity stamps the child run identity onto
// the row (checkpoint and final writes share it) and writes to the unique
// per-invocation fragment filename when a run identifier is present.
func perfScanWriteLangFragmentWithIdentity(outDir string, row *perfScanLanguage, runID, configDigest string) error {
	if row.ChildRunID == "" {
		row.ChildRunID = runID
	}
	if row.ConfigDigest == "" {
		row.ConfigDigest = configDigest
	}
	dir := filepath.Join(outDir, "langs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(row, "", "  ")
	if err != nil {
		return err
	}
	final := perfScanLangFragmentPath(outDir, row.Language, row.ChildRunID)
	tmp := fmt.Sprintf("%s.tmp.%d", final, os.Getpid())
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

func perfScanSetActiveFile(row *perfScanLanguage, file perfScanCorpusFile, index, total int) {
	activeFileIndex := index
	activeFileBytes := file.size
	row.ActiveFile = file.rel
	row.ActiveFileIndex = &activeFileIndex
	row.ActiveFileBytes = &activeFileBytes
	row.activeFileDetail = fmt.Sprintf("measuring file %d/%d: %s (%d bytes)", index, total, file.rel, file.size)
	row.Detail = row.activeFileDetail
}

func perfScanSetActiveAttempt(row *perfScanLanguage, axis, impl, phase string, attempt int) {
	row.ActiveAxis = axis
	row.ActiveImpl = impl
	row.ActivePhase = phase
	if attempt > 0 {
		activeAttempt := attempt
		row.ActiveAttempt = &activeAttempt
	} else {
		row.ActiveAttempt = nil
	}

	attemptDetail := fmt.Sprintf("%s/%s/%s", axis, impl, phase)
	if attempt > 0 {
		attemptDetail = fmt.Sprintf("%s attempt %d", attemptDetail, attempt)
	}
	if row.activeFileDetail != "" {
		row.Detail = row.activeFileDetail + "; " + attemptDetail
	} else if row.Detail != "" {
		row.Detail += "; " + attemptDetail
	} else {
		row.Detail = "measuring " + attemptDetail
	}
}

func perfScanClearActiveAttempt(row *perfScanLanguage) {
	row.ActiveAxis = ""
	row.ActiveImpl = ""
	row.ActivePhase = ""
	row.ActiveAttempt = nil
	if row.activeFileDetail != "" {
		row.Detail = row.activeFileDetail
	}
}

// perfScanClearActiveFile resets active-file tracking and its file-progress
// detail message.
func perfScanClearActiveFile(row *perfScanLanguage) {
	perfScanClearActiveAttempt(row)
	row.ActiveFile = ""
	row.ActiveFileIndex = nil
	row.ActiveFileBytes = nil
	row.activeFileDetail = ""
	row.Detail = ""
}

func perfScanMeasureLanguage(t *testing.T, lang string, cfg perfScanConfig, flush func(*perfScanLanguage)) *perfScanLanguage {
	return perfScanMeasureLanguageWithStaticOracleBuilder(t, lang, cfg, flush, buildStaticCPerfOracle)
}

func perfScanMeasureLanguageWithStaticOracleBuilder(
	t *testing.T,
	lang string,
	cfg perfScanConfig,
	flush func(*perfScanLanguage),
	buildStaticOracle func(string) (*staticCPerfOracle, error),
) *perfScanLanguage {
	start := time.Now()
	row := &perfScanLanguage{
		Language: lang,
		Status:   perfScanStatusRunning,
		Verdict:  perfScanBucketNoData,
		Axes:     map[string]*perfScanLangAxis{},
	}
	finish := func(status, detail string) *perfScanLanguage {
		row.Status = status
		row.Detail = detail
		row.ElapsedMS = time.Since(start).Milliseconds()
		return row
	}

	if parityLanguageExcluded(lang) {
		return finish("excluded", "excluded by GTS_PARITY_SKIP_LANGS")
	}
	entry, ok := parityEntriesByName[lang]
	if !ok {
		return finish("no_registry_entry", "language not present in grammars registry")
	}
	report, ok := paritySupportForName(lang)
	if !ok || report.Backend == grammars.ParseBackendUnsupported {
		return finish("unsupported_backend", fmt.Sprintf("parse backend %q", report.Backend))
	}
	row.Backend = string(report.Backend)
	if reason := paritySkipReason(lang); reason != "" {
		row.Notes = append(row.Notes, "known structural mismatch (timed anyway): "+reason)
	}

	var staticOracle *staticCPerfOracle
	defer func() { staticOracle.Close() }()
	prepareStaticOracle := func() error {
		if staticOracle != nil {
			return nil
		}
		if buildStaticOracle == nil {
			return errors.New("builder is not configured")
		}
		oracle, err := buildStaticOracle(lang)
		if err != nil {
			return err
		}
		if oracle == nil {
			return errors.New("builder returned no oracle")
		}
		staticOracle = oracle
		identity := staticOracle.identity
		row.Oracle = &identity
		return nil
	}

	langRoot := realCorpusBenchmarkLanguageRoot(t, cfg.CorpusRoot, lang)
	if st, err := os.Stat(langRoot); err != nil || !st.IsDir() {
		detail := fmt.Sprintf("no corpus directory at %s", langRoot)
		if err := prepareStaticOracle(); err != nil {
			return finish("no_corpus", fmt.Sprintf("%s; build locked static C oracle: %v", detail, err))
		}
		return finish("no_corpus", detail)
	}
	files, err := perfScanSelectFiles(t, lang, cfg, langRoot)
	if err != nil {
		if oracleErr := prepareStaticOracle(); oracleErr != nil {
			return finish("no_corpus_files", fmt.Sprintf("%v; build locked static C oracle: %v", err, oracleErr))
		}
		return finish("no_corpus_files", err.Error())
	}
	row.FilesSelected = len(files)
	if flush != nil {
		row.ElapsedMS = time.Since(start).Milliseconds()
		flush(row)
	}

	cLang, err := ParityCLanguage(lang)
	if err != nil {
		if skipReason := parityReferenceSkipReason(err); skipReason != "" {
			return finish("no_c_reference", "known C reference skip: "+skipReason)
		}
		return finish("no_c_reference", fmt.Sprintf("load C parser: %v", err))
	}
	cgoIdentity, err := COracleIdentity(lang)
	if err != nil {
		return finish("no_c_reference", fmt.Sprintf("load C parser identity: %v", err))
	}
	if err := prepareStaticOracle(); err != nil {
		return finish("no_static_c_oracle", fmt.Sprintf("build locked static C oracle: %v", err))
	}

	goLang := entry.Language()
	if goLang == nil {
		return finish("error", "grammars registry returned nil Go language")
	}

	m := &perfScanLangMeasurer{
		cfg:           cfg,
		lang:          lang,
		entry:         entry,
		report:        report,
		goLang:        goLang,
		cLang:         cLang,
		cgoGrammarSO:  cgoIdentity.GrammarArtifactPath,
		cgoGrammarSHA: cgoIdentity.GrammarArtifactSHA256,
		staticC:       staticOracle,
		budget:        time.Duration(cfg.FileBudgetMS) * time.Millisecond,
		goPsr:         gotreesitter.NewParser(goLang),
		editMax:       perfScanEnvIntDefault(perfScanEnvEditCands, 16),
	}
	m.goPsr.SetTimeoutMicros(uint64(m.budget.Microseconds()))
	cParser := sitter.NewParser()
	if err := cParser.SetLanguage(cLang); err != nil {
		cParser.Close()
		return finish("no_c_reference", fmt.Sprintf("C SetLanguage: %v", err))
	}
	cParser.SetTimeoutMicros(uint64(m.budget.Microseconds()))
	m.cPsr = cParser
	defer cParser.Close()

	measurementStatus := perfScanStatusOK
	var measurementDetails []string
	for i, file := range files {
		perfScanSetActiveFile(row, file, i+1, len(files))
		if flush != nil {
			row.ElapsedMS = time.Since(start).Milliseconds()
			flush(row)
		}
		src, err := os.ReadFile(file.path)
		if err != nil {
			row.Notes = append(row.Notes, fmt.Sprintf("read %s: %v", file.rel, err))
			perfScanClearActiveFile(row)
			row.Detail = fmt.Sprintf("read error on file %d/%d: %s: %v", i+1, len(files), file.rel, err)
			if flush != nil {
				row.ElapsedMS = time.Since(start).Milliseconds()
				flush(row)
			}
			continue
		}
		fileRow := &perfScanFile{
			Path:             file.rel,
			Bytes:            len(src),
			MeasurementOrder: "go_then_static_c",
			Axes:             map[string]*perfScanFileAxis{},
		}
		m.staticCFirst = staticCFirstFor(lang, i)
		if m.staticCFirst {
			fileRow.MeasurementOrder = "static_c_then_go"
		}
		m.staticAdmissionStatus = ""
		m.staticAdmissionDetail = ""
		m.staticAdmissionStop = nil
		if flush != nil {
			perfScanSetActiveAttempt(row, perfScanAxisFull, "c", "oracle_admission", 1)
			row.ElapsedMS = time.Since(start).Milliseconds()
			flush(row)
		}
		admission, admissionErr := m.admitStaticOracle(src)
		fileRow.OracleAdmission = admission
		if admissionErr != nil {
			status := staticCOracleErrorStatus(admissionErr)
			admission.Status = status
			admission.Detail = admissionErr.Error()
			m.staticAdmissionStatus = status
			m.staticAdmissionDetail = admissionErr.Error()
			m.staticAdmissionStop = staticCOracleErrorStop(admissionErr)
			if measurementStatus == perfScanStatusOK {
				measurementStatus = status
			}
			measurementDetails = append(measurementDetails, fmt.Sprintf("%s: %s: %v", file.rel, status, admissionErr))
		}
		perfScanClearActiveAttempt(row)
		m.progress = nil
		if flush != nil {
			fileIndex := i + 1
			fileTotal := len(files)
			activeFile := file
			m.progress = func(axis, impl, phase string, attempt int) {
				perfScanSetActiveFile(row, activeFile, fileIndex, fileTotal)
				perfScanSetActiveAttempt(row, axis, impl, phase, attempt)
				row.ElapsedMS = time.Since(start).Milliseconds()
				flush(row)
			}
		}
		for _, axis := range cfg.Axes {
			if axis == perfScanAxisFull {
				fileRow.Axes[axis], fileRow.Classification = m.measureFull(src)
				continue
			}
			if admissionErr != nil {
				fileRow.Axes[axis] = &perfScanFileAxis{Status: m.staticAdmissionStatus, Detail: m.staticAdmissionDetail, Verdict: perfScanBucketNoData}
				continue
			}
			fileRow.Axes[axis] = m.measureFileAxis(axis, src)
		}
		row.Files = append(row.Files, fileRow)
		row.FilesMeasured++
		row.BytesMeasured += int64(len(src))
		perfScanClearActiveFile(row)
		if flush != nil {
			row.ElapsedMS = time.Since(start).Milliseconds()
			flush(row)
		}
	}

	perfScanAggregateLanguage(row, cfg)
	if measurementStatus != perfScanStatusOK {
		return finish(measurementStatus, strings.Join(measurementDetails, "; "))
	}
	return finish(perfScanStatusOK, "")
}

func TestPerfScanMissingCorpusPinsStaticOracleIdentityUnit(t *testing.T) {
	cfg := perfScanConfig{
		CorpusRoot: filepath.Join(t.TempDir(), "missing"),
		Axes:       []string{perfScanAxisFull},
	}
	want := perfScanTestOracleIdentity("go")
	buildCalls := 0
	closeCalls := 0
	row := perfScanMeasureLanguageWithStaticOracleBuilder(t, "go", cfg, nil, func(language string) (*staticCPerfOracle, error) {
		buildCalls++
		if language != "go" {
			t.Fatalf("static oracle language = %q, want go", language)
		}
		return &staticCPerfOracle{
			identity: *want,
			cleanup:  func() { closeCalls++ },
		}, nil
	})
	if row.Status != "no_corpus" {
		t.Fatalf("missing corpus status = %q, want no_corpus: %s", row.Status, row.Detail)
	}
	if row.Oracle == nil || row.Oracle.Common != want.Common ||
		row.Oracle.Language.Language != want.Language.Language ||
		row.Oracle.Language.GrammarCommit != want.Language.GrammarCommit ||
		row.Oracle.Language.BuildKeySHA256 != want.Language.BuildKeySHA256 ||
		row.Oracle.Language.ArtifactSHA256 != want.Language.ArtifactSHA256 {
		t.Fatalf("missing corpus lost locked static C identity: got=%+v want=%+v", row.Oracle, want)
	}
	if buildCalls != 1 || closeCalls != 1 {
		t.Fatalf("static oracle lifecycle builds=%d closes=%d, want 1/1", buildCalls, closeCalls)
	}
	if row.FilesSelected != 0 || row.FilesMeasured != 0 || len(row.Files) != 0 {
		t.Fatalf("identity preparation widened measurement scope: %+v", row)
	}
	board, err := perfScanOracleBoardFromRows([]*perfScanLanguage{row})
	if err != nil {
		t.Fatalf("assemble no-corpus oracle board: %v", err)
	}
	if len(board.Languages) != 1 || board.Languages[0].Language != "go" {
		t.Fatalf("no-corpus oracle board = %+v", board)
	}
}

func TestPerfScanEmptyCorpusPinsStaticOracleIdentityUnit(t *testing.T) {
	corpusRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(corpusRoot, "go"), 0o755); err != nil {
		t.Fatalf("create empty corpus: %v", err)
	}
	cfg := perfScanConfig{
		CorpusRoot: corpusRoot,
		Axes:       []string{perfScanAxisFull},
	}
	want := perfScanTestOracleIdentity("go")
	buildCalls := 0
	closeCalls := 0
	row := perfScanMeasureLanguageWithStaticOracleBuilder(t, "go", cfg, nil, func(language string) (*staticCPerfOracle, error) {
		buildCalls++
		if language != "go" {
			t.Fatalf("static oracle language = %q, want go", language)
		}
		return &staticCPerfOracle{
			identity: *want,
			cleanup:  func() { closeCalls++ },
		}, nil
	})
	if row.Status != "no_corpus_files" {
		t.Fatalf("empty corpus status = %q, want no_corpus_files: %s", row.Status, row.Detail)
	}
	if row.Oracle == nil || row.Oracle.Common != want.Common ||
		row.Oracle.Language.Language != want.Language.Language ||
		row.Oracle.Language.GrammarCommit != want.Language.GrammarCommit ||
		row.Oracle.Language.BuildKeySHA256 != want.Language.BuildKeySHA256 ||
		row.Oracle.Language.ArtifactSHA256 != want.Language.ArtifactSHA256 {
		t.Fatalf("empty corpus lost locked static C identity: got=%+v want=%+v", row.Oracle, want)
	}
	if buildCalls != 1 || closeCalls != 1 {
		t.Fatalf("static oracle lifecycle builds=%d closes=%d, want 1/1", buildCalls, closeCalls)
	}
	if row.FilesSelected != 0 || row.FilesMeasured != 0 || len(row.Files) != 0 {
		t.Fatalf("identity preparation widened measurement scope: %+v", row)
	}
	board, err := perfScanOracleBoardFromRows([]*perfScanLanguage{row})
	if err != nil {
		t.Fatalf("assemble empty-corpus oracle board: %v", err)
	}
	if len(board.Languages) != 1 || board.Languages[0].Language != "go" {
		t.Fatalf("empty-corpus oracle board = %+v", board)
	}
}

func TestPerfScanMissingCorpusFailsClosedOnStaticOracleErrorUnit(t *testing.T) {
	cfg := perfScanConfig{CorpusRoot: filepath.Join(t.TempDir(), "missing")}
	row := perfScanMeasureLanguageWithStaticOracleBuilder(t, "go", cfg, nil, func(string) (*staticCPerfOracle, error) {
		return nil, errors.New("fixture build failure")
	})
	if row.Status != "no_corpus" || row.Oracle != nil || !strings.Contains(row.Detail, "fixture build failure") {
		t.Fatalf("static oracle failure did not fail the missing-corpus row closed: %+v", row)
	}
	if _, err := perfScanOracleBoardFromRows([]*perfScanLanguage{row}); err == nil {
		t.Fatal("missing static oracle identity produced an authenticated board")
	}
}

type perfScanCorpusFile struct {
	path string
	rel  string
	size int64
}

type perfScanWalkDirFunc func(root string, fn fs.WalkDirFunc) error

func perfScanSelectFiles(t *testing.T, lang string, cfg perfScanConfig, langRoot string) ([]perfScanCorpusFile, error) {
	return perfScanSelectFilesWithWalker(t, lang, cfg, langRoot, filepath.WalkDir)
}

func perfScanSelectFilesWithWalker(t *testing.T, lang string, cfg perfScanConfig, langRoot string, walk perfScanWalkDirFunc) ([]perfScanCorpusFile, error) {
	if walk == nil {
		walk = filepath.WalkDir
	}
	filters := realCorpusBenchmarkFileFiltersFor(t, lang, cfg.CorpusRoot)
	var all []perfScanCorpusFile
	err := walk(langRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk %s: %w", path, err)
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".gradle", "bazel-bin", "bazel-out", "bazel-testlogs", "build", "node_modules", "target":
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(langRoot, path)
		if err != nil {
			return fmt.Errorf("path %s relative to %s: %w", path, langRoot, err)
		}
		rel = filepath.ToSlash(rel)
		if !realCorpusBenchmarkFileAllowed(rel, filters) {
			return nil
		}
		if perfScanPathExcluded(lang, rel, cfg.ExcludePaths) {
			return nil
		}
		size := info.Size()
		if cfg.MinFileBytes > 0 && size < int64(cfg.MinFileBytes) {
			return nil
		}
		if cfg.MaxFileBytes > 0 && size > int64(cfg.MaxFileBytes) {
			return nil
		}
		all = append(all, perfScanCorpusFile{path: path, rel: rel, size: size})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %v", langRoot, err)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("no corpus files matched under %s", langRoot)
	}
	switch cfg.Order {
	case "path":
		sort.Slice(all, func(i, j int) bool { return all[i].rel < all[j].rel })
	case "smallest":
		sort.Slice(all, func(i, j int) bool {
			if all[i].size != all[j].size {
				return all[i].size < all[j].size
			}
			return all[i].rel < all[j].rel
		})
	default: // largest
		sort.Slice(all, func(i, j int) bool {
			if all[i].size != all[j].size {
				return all[i].size > all[j].size
			}
			return all[i].rel < all[j].rel
		})
	}
	if cfg.MaxFiles > 0 && len(all) > cfg.MaxFiles {
		all = all[:cfg.MaxFiles]
	}
	// Deterministic final ordering by path within the selected set.
	sort.Slice(all, func(i, j int) bool { return all[i].rel < all[j].rel })
	return all, nil
}

// ---------------------------------------------------------------------------
// Measurement core.
// ---------------------------------------------------------------------------

type perfScanLangMeasurer struct {
	cfg                   perfScanConfig
	lang                  string
	entry                 grammars.LangEntry
	report                grammars.ParseSupport
	goLang                *gotreesitter.Language
	cLang                 *sitter.Language
	cgoGrammarSO          string
	cgoGrammarSHA         string
	goPsr                 *gotreesitter.Parser
	cPsr                  *sitter.Parser
	staticC               *staticCPerfOracle
	staticCFirst          bool
	staticAdmissionStatus string
	staticAdmissionDetail string
	staticAdmissionStop   *perfScanStop
	budget                time.Duration
	editMax               int
	progress              func(axis, impl, phase string, attempt int)
	// Full-axis hooks are nil in production and exist so protocol tests can
	// deterministically separate timed failures from classification probes.
	goFullAttempt func(src []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt)
	cFullAttempt  func(src []byte, oldTree *sitter.Tree, keepTree bool) (*sitter.Tree, perfScanAttempt)
	// Incremental-axis hooks are nil in production. goIncrementalAttempt
	// replaces goAttemptIncremental (used by the noedit/edit axes and by
	// findEditCase); releaseGo, when set, replaces releaseGoTree for the
	// owned-handle releases in measureNoEdit/measureEdit so a test can
	// count releases per pointer without calling the real Release on a
	// tree that is still in use.
	goIncrementalAttempt func(src []byte, old *gotreesitter.Tree, keepTree bool) (*gotreesitter.Tree, perfScanAttempt)
	releaseGo            func(*gotreesitter.Tree)
}

type perfScanAttempt struct {
	ns     int64
	status string // "" == ok
	detail string
	stop   *perfScanStop
}

func (m *perfScanLangMeasurer) benchCase(src []byte) realCorpusBenchmarkCase {
	return realCorpusBenchmarkCase{
		name:   m.lang,
		path:   m.lang,
		source: src,
		entry:  m.entry,
		report: m.report,
		goLang: m.goLang,
		cLang:  m.cLang,
	}
}

func (m *perfScanLangMeasurer) checkpoint(axis, impl, phase string, attempt int) {
	if m.progress != nil {
		m.progress(axis, impl, phase, attempt)
	}
}

func (m *perfScanLangMeasurer) attemptGoFull(src []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
	if m.goFullAttempt != nil {
		return m.goFullAttempt(src, keepTree)
	}
	return m.goAttemptFullForClassification(src, keepTree)
}

func (m *perfScanLangMeasurer) attemptCFull(src []byte, oldTree *sitter.Tree, keepTree bool) (*sitter.Tree, perfScanAttempt) {
	if m.cFullAttempt != nil {
		return m.cFullAttempt(src, oldTree, keepTree)
	}
	return m.cAttempt(src, oldTree, keepTree)
}

// goAttemptFull runs one timed Go full parse. The returned tree is nil unless
// the parse completed cleanly.
func (m *perfScanLangMeasurer) goAttemptFull(src []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
	return m.goAttemptFullWithRetention(src, keepTree, false)
}

// goAttemptFullForClassification preserves a valid rejected tree when the
// caller asks to retain it, allowing diagnostics to inspect the rejection
// before measureFull releases the tree.
func (m *perfScanLangMeasurer) goAttemptFullForClassification(src []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
	return m.goAttemptFullWithRetention(src, keepTree, keepTree)
}

func (m *perfScanLangMeasurer) goAttemptFullWithRetention(src []byte, keepTree, retainRejected bool) (*gotreesitter.Tree, perfScanAttempt) {
	var tree *gotreesitter.Tree
	var err error
	att := perfScanAttempt{}
	panicked := perfScanRecover(func() {
		start := time.Now()
		switch m.report.Backend {
		case grammars.ParseBackendTokenSource:
			if m.entry.TokenSourceFactory == nil {
				err = fmt.Errorf("token source backend without factory")
				return
			}
			tree, err = m.goPsr.ParseWithTokenSource(src, m.entry.TokenSourceFactory(src, m.goLang))
		default:
			tree, err = m.goPsr.Parse(src)
		}
		att.ns = time.Since(start).Nanoseconds()
	})
	return m.classifyGoAttemptWithRetention(tree, err, panicked, src, keepTree, retainRejected, att)
}

func (m *perfScanLangMeasurer) goAttemptIncremental(src []byte, oldTree *gotreesitter.Tree, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
	if m.goIncrementalAttempt != nil {
		return m.goIncrementalAttempt(src, oldTree, keepTree)
	}
	var tree *gotreesitter.Tree
	var err error
	att := perfScanAttempt{}
	panicked := perfScanRecover(func() {
		start := time.Now()
		switch m.report.Backend {
		case grammars.ParseBackendTokenSource:
			if m.entry.TokenSourceFactory == nil {
				err = fmt.Errorf("token source backend without factory")
				return
			}
			tree, err = m.goPsr.ParseIncrementalWithTokenSource(src, oldTree, m.entry.TokenSourceFactory(src, m.goLang))
		default:
			tree, err = m.goPsr.ParseIncremental(src, oldTree)
		}
		att.ns = time.Since(start).Nanoseconds()
	})
	return m.classifyGoAttempt(tree, err, panicked, src, keepTree, att)
}

func (m *perfScanLangMeasurer) classifyGoAttempt(tree *gotreesitter.Tree, err error, panicked string, src []byte, keepTree bool, att perfScanAttempt) (*gotreesitter.Tree, perfScanAttempt) {
	return m.classifyGoAttemptWithRetention(tree, err, panicked, src, keepTree, false, att)
}

func (m *perfScanLangMeasurer) classifyGoAttemptWithRetention(tree *gotreesitter.Tree, err error, panicked string, src []byte, keepTree, retainRejected bool, att perfScanAttempt) (*gotreesitter.Tree, perfScanAttempt) {
	if panicked != "" {
		att.status = "go_panic"
		att.detail = panicked
		releaseGoTree(tree)
		return nil, att
	}
	if err != nil {
		att.status = "go_error"
		att.detail = err.Error()
		releaseGoTree(tree)
		return nil, att
	}
	if tree == nil || tree.RootNode() == nil {
		att.status = "go_error"
		att.detail = "nil tree"
		releaseGoTree(tree)
		return nil, att
	}
	if tree.ParseStoppedEarly() {
		reason := tree.ParseStopReason()
		att.stop = perfScanGoParserStop(reason, m.budget)
		att.status = "go_stopped"
		if reason == gotreesitter.ParseStopTimeout {
			att.status = "go_timeout"
		} else if att.stop.Class == perfScanStopParserBudget {
			att.status = "go_budget_stop"
		}
		att.detail = att.stop.Detail
		if keepTree && retainRejected {
			return tree, att
		}
		releaseGoTree(tree)
		return nil, att
	}
	// Coverage + internal-consistency verdict (wave2b): status=ok must mean the
	// result tree COVERS the input AND its runtime error signals are self-
	// consistent — not merely "finished within wall-clock". No C oracle: these
	// are pure internal-consistency checks on the returned tree.
	root := tree.RootNode()
	rt := tree.ParseRuntime()
	got, want := root.EndByte(), uint32(len(src))
	if got != want {
		// The result tree does not span the input. Always a failure, but flag
		// whether the truncation is SILENT (the wave2b class: no reliable error
		// signal at all) vs. honestly flagged. The library contract is that a
		// truncated returned tree carries Truncated=true OR root.HasError().
		signal := "flagged"
		if !rt.Truncated && !root.HasError() {
			signal = "SILENT"
		}
		att.status = "go_error"
		att.detail = fmt.Sprintf("truncated[%s]: root.EndByte=%d want=%d hasErr=%v Truncated=%v",
			signal, got, want, root.HasError(), rt.Truncated)
		if keepTree && retainRejected {
			return tree, att
		}
		releaseGoTree(tree)
		return nil, att
	}
	// The root spans the input from here on. Enforce consistency so a covered
	// tree cannot masquerade as clean.
	if rt.Truncated {
		// Coverage and the Truncated flag disagree: an internal inconsistency.
		att.status = "go_error"
		att.detail = fmt.Sprintf("inconsistent: root covers %d but ParseRuntime.Truncated=true", got)
		if keepTree && retainRejected {
			return tree, att
		}
		releaseGoTree(tree)
		return nil, att
	}
	if root.IsError() {
		// A full-span ERROR root is a degenerate parse (whole input recovered as
		// one ERROR node); 'ok' used to mask this (the webworker case).
		att.status = "go_error"
		att.detail = "error_root: root symbol is ERROR spanning the input"
		if keepTree && retainRejected {
			return tree, att
		}
		releaseGoTree(tree)
		return nil, att
	}
	if !keepTree {
		releaseGoTree(tree)
		return nil, att
	}
	return tree, att
}

func (m *perfScanLangMeasurer) cAttempt(src []byte, oldTree *sitter.Tree, keepTree bool) (*sitter.Tree, perfScanAttempt) {
	att := perfScanAttempt{}
	start := time.Now()
	tree := m.cPsr.Parse(src, oldTree)
	att.ns = time.Since(start).Nanoseconds()
	if tree == nil {
		// The C API returns a nil tree when the timeout fires; the parser must
		// be reset before it can parse a different document.
		m.cPsr.Reset()
		att.status = "c_timeout"
		att.detail = fmt.Sprintf("nil tree (halted at file budget %s)", m.budget)
		att.stop = &perfScanStop{
			Class:          perfScanStopCTimeout,
			Implementation: "c",
			Detail:         att.detail,
		}
		return nil, att
	}
	if !isCompleteRealCorpusCTree(tree, src) {
		att.status = "c_error"
		att.detail = "truncated C tree"
		tree.Close()
		return nil, att
	}
	if !keepTree {
		tree.Close()
		return nil, att
	}
	return tree, att
}

func (m *perfScanLangMeasurer) runCgoOracleAdmission(src []byte, sourceSHA string) (*perfScanCgoAdmissionResult, int64, error) {
	resultFile, err := os.CreateTemp("", "gts-cgo-oracle-admission-*.json")
	if err != nil {
		return nil, 0, newStaticCOracleError(staticCStatusAdmissionError, fmt.Sprintf("create cgo admission result: %v", err))
	}
	resultPath := resultFile.Name()
	if err := resultFile.Close(); err != nil {
		_ = os.Remove(resultPath)
		return nil, 0, newStaticCOracleError(staticCStatusAdmissionError, fmt.Sprintf("close cgo admission result: %v", err))
	}
	defer os.Remove(resultPath)

	self, err := os.Executable()
	if err != nil {
		return nil, 0, newStaticCOracleError(staticCStatusAdmissionError, fmt.Sprintf("resolve cgo admission executable: %v", err))
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, 0, newStaticCOracleError(staticCStatusAdmissionError, fmt.Sprintf("resolve cgo admission working directory: %v", err))
	}
	wallBudget := 2*m.budget + staticCPerfWallGrace
	ctx, cancel := context.WithTimeout(context.Background(), wallBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, self,
		"-test.run=^TestPerfScanCgoOracleAdmissionChild$",
		"-test.timeout=0",
		"-test.v=true",
	)
	cmd.Dir = cwd
	cmd.Stdin = bytes.NewReader(src)
	var childOutput bytes.Buffer
	cmd.Stdout = &childOutput
	cmd.Stderr = &childOutput
	lang := m.lang
	if lang == "" && m.staticC != nil {
		lang = m.staticC.identity.Language.Language
	}
	grammarSO := m.cgoGrammarSO
	grammarSHA := m.cgoGrammarSHA
	if grammarSO == "" || !staticCSHA256Identity(grammarSHA) {
		identity, identityErr := COracleIdentity(lang)
		if identityErr != nil {
			return nil, 0, newStaticCOracleError(staticCStatusAdmissionError, fmt.Sprintf("resolve cgo grammar identity: %v", identityErr))
		}
		grammarSO = identity.GrammarArtifactPath
		grammarSHA = identity.GrammarArtifactSHA256
		m.cgoGrammarSO = grammarSO
		m.cgoGrammarSHA = grammarSHA
	}
	cmd.Env = perfScanMergeEnv(os.Environ(), map[string]string{
		perfScanEnvGate:         "1",
		perfScanEnvLang:         lang,
		perfScanEnvFileBudget:   strconv.FormatInt(m.budget.Milliseconds(), 10),
		perfScanEnvCgoResult:    resultPath,
		perfScanEnvCgoGrammarSO: grammarSO,
		perfScanEnvCgoGrammarID: grammarSHA,
	})

	runErr, childStop, peakRSSBytes := perfScanRunDirectChild(ctx, cmd, m.cfg.CgoAdmissionRSSMB)
	result, resultErr := perfScanReadCgoAdmissionResult(resultPath)
	phase := "unknown"
	if result != nil && result.Phase != "" {
		phase = result.Phase
	}
	output := strings.TrimSpace(childOutput.String())
	if len(output) > 2048 {
		output = output[len(output)-2048:]
	}
	if childStop != nil {
		stop := *childStop
		stop.Implementation = "c"
		stop.Phase = "oracle_admission"
		stop.Attempt = 1
		stop.Detail = fmt.Sprintf("cgo parity admission child stopped during %s: %s (peak RSS %s)",
			phase, childStop.Detail, perfScanFmtRSS(peakRSSBytes))
		status := staticCStatusTransportError
		switch stop.Class {
		case perfScanStopRSSLimit, perfScanStopOOMOrKill:
			status = staticCStatusResourceLimit
		case perfScanStopWallTimeout:
			if phase == perfScanCgoPhaseDigest {
				status = staticCStatusDigestTimeout
			} else {
				status = staticCStatusParserTimeout
			}
		}
		return result, peakRSSBytes, newStaticCOracleStoppedError(status, stop.Detail, &stop)
	}
	if runErr != nil {
		detail := fmt.Sprintf("cgo parity admission child failed during %s: %v", phase, runErr)
		if output != "" {
			detail += " | child output: " + output
		}
		return result, peakRSSBytes, newStaticCOracleError(staticCStatusTransportError, detail)
	}
	if resultErr != nil {
		return nil, peakRSSBytes, newStaticCOracleError(staticCStatusProtocolError, fmt.Sprintf("read cgo parity admission result: %v", resultErr))
	}
	if result.Schema != perfScanCgoAdmissionSchema {
		return result, peakRSSBytes, newStaticCOracleError(staticCStatusProtocolError, fmt.Sprintf("cgo parity admission schema=%q", result.Schema))
	}
	if result.SourceSHA256 != sourceSHA {
		return result, peakRSSBytes, newStaticCOracleError(staticCStatusProtocolError, fmt.Sprintf(
			"cgo parity admission source digest=%q, want %q", result.SourceSHA256, sourceSHA))
	}
	if result.Status != perfScanCgoAdmissionOK {
		if !staticCAdmissionFailureStatus(result.Status) || strings.TrimSpace(result.Detail) == "" {
			return result, peakRSSBytes, newStaticCOracleError(staticCStatusProtocolError, fmt.Sprintf(
				"cgo parity admission returned status=%q detail=%q", result.Status, result.Detail))
		}
		return result, peakRSSBytes, newStaticCOracleError(result.Status, result.Detail)
	}
	if result.Phase != perfScanCgoPhaseComplete || !staticCSHA256Identity(result.ParityDeepSHA256) || result.Detail != "" {
		return result, peakRSSBytes, newStaticCOracleError(staticCStatusProtocolError, "cgo parity admission success result is incomplete")
	}
	return result, peakRSSBytes, nil
}

// admitStaticOracle proves that the per-language static timing artifact and
// the single in-process parity binding materialize the same deep tree for this
// exact source before any C timing sample is accepted.
func (m *perfScanLangMeasurer) admitStaticOracle(src []byte) (*perfScanOracleAdmission, error) {
	admission := &perfScanOracleAdmission{DigestFormat: "gts-deep-tree-v1"}
	if m.staticC == nil {
		return admission, newStaticCOracleError(staticCStatusAdmissionError, "static C oracle is not configured")
	}
	staticDigest, sourceSHA, err := m.staticC.deepDigest(src, m.budget)
	admission.SourceSHA256 = sourceSHA
	admission.StaticDeepSHA256 = staticDigest
	if err != nil {
		return admission, err
	}
	result, peakRSSBytes, err := m.runCgoOracleAdmission(src, sourceSHA)
	admission.CgoGrammarSHA256 = m.cgoGrammarSHA
	admission.CgoPeakRSSBytes = peakRSSBytes
	admission.Stop = staticCOracleErrorStop(err)
	if result != nil {
		admission.ParityDeepSHA256 = result.ParityDeepSHA256
	}
	if err != nil {
		return admission, err
	}
	if staticDigest != result.ParityDeepSHA256 {
		return admission, newStaticCOracleError(staticCStatusMismatch, fmt.Sprintf(
			"static/cgo parity deep digest mismatch: static=%s parity=%s", staticDigest, result.ParityDeepSHA256))
	}
	admission.Admitted = true
	return admission, nil
}

func perfScanGoParserStop(reason gotreesitter.ParseStopReason, budget time.Duration) *perfScanStop {
	class := perfScanStopParserStopped
	switch reason {
	case gotreesitter.ParseStopTimeout:
		class = perfScanStopParserTimeout
	case gotreesitter.ParseStopMemoryBudget,
		gotreesitter.ParseStopNodeLimit,
		gotreesitter.ParseStopIterationLimit,
		gotreesitter.ParseStopStackDepthLimit:
		class = perfScanStopParserBudget
	}
	return &perfScanStop{
		Class:          class,
		Reason:         string(reason),
		Implementation: "go",
		Detail:         fmt.Sprintf("parse stopped early (%v) at file budget %s", reason, budget),
	}
}

// perfScanRecordStop applies causal-stop precedence for one axis: a Go stop
// already recorded is never overwritten by a later non-Go stop, so the hard
// gate retains the causal Go failure. The secondary failure detail is kept
// in the axis detail for diagnosis.
func perfScanRecordStop(out *perfScanFileAxis, stop *perfScanStop) {
	if out == nil || stop == nil {
		return
	}
	if out.Stop != nil && out.Stop.Implementation == "go" && stop.Implementation != "go" {
		if stop.Detail != "" && !strings.Contains(out.Detail, stop.Detail) {
			out.Detail = strings.TrimSpace(out.Detail + " " + stop.Detail)
		}
		return
	}
	recorded := *stop
	out.Stop = &recorded
}

func perfScanRecordAttemptStop(out *perfScanFileAxis, att perfScanAttempt, phase string, attempt int) {
	if out == nil || att.stop == nil {
		return
	}
	stop := *att.stop
	stop.Phase = phase
	stop.Attempt = attempt
	perfScanRecordStop(out, &stop)
}

func perfScanRecover(fn func()) (panicked string) {
	defer func() {
		if r := recover(); r != nil {
			panicked = fmt.Sprintf("panic: %v", r)
		}
	}()
	fn()
	return ""
}

func (m *perfScanLangMeasurer) measureFileAxis(axis string, src []byte) *perfScanFileAxis {
	switch axis {
	case perfScanAxisFull:
		out, _ := m.measureFull(src)
		return out
	case perfScanAxisNoEdit:
		return m.measureNoEdit(src)
	case perfScanAxisEdit:
		return m.measureEdit(src)
	default:
		return &perfScanFileAxis{Status: "skipped", Detail: "unknown axis " + axis}
	}
}

func perfScanClassifyGoFull(tree *gotreesitter.Tree, att perfScanAttempt, source []byte) *perfScanFileClassification {
	status := att.status
	if status == "" {
		status = perfScanStatusOK
	}
	classification := &perfScanFileClassification{
		Class:    perfScanClassError,
		Reason:   att.detail,
		GoStatus: status,
	}
	if tree != nil && tree.RootNode() != nil {
		root := tree.RootNode()
		classification.FullSpan = uint64(root.StartByte()) <= uint64(leadingPaddingEnd(source)) && root.EndByte() == uint32(len(source))
		classification.RootHasError = root.HasError() || root.IsError()
		classification.StoppedEarly = tree.ParseStoppedEarly()
		classification.RecoveryNodeMemoPeakTier = "none"
	}
	if att.stop != nil {
		classification.Class = perfScanClassStopped
		classification.StoppedEarly = true
		classification.StopReason = att.stop.Reason
		if classification.Reason == "" {
			classification.Reason = att.stop.Detail
		}
		if classification.Reason == "" {
			classification.Reason = "Go full parse stopped before acceptance"
		}
		return classification
	}
	if att.status != "" {
		if classification.Reason == "" {
			classification.Reason = "Go full parse did not produce an accepted full-span tree"
		}
		return classification
	}
	if tree == nil || tree.RootNode() == nil {
		classification.Reason = "Go full parse returned a nil tree"
		return classification
	}

	root := tree.RootNode()
	if IsAcceptedFullSpanCleanGoTree(tree, source) {
		classification.Class = perfScanClassClean
		classification.Reason = "accepted full-span Go tree without ERROR nodes"
		return classification
	}
	if classification.StoppedEarly {
		classification.Class = perfScanClassStopped
		classification.StopReason = string(tree.ParseStopReason())
		classification.Reason = fmt.Sprintf("Go full parse stopped early (%s)", classification.StopReason)
		return classification
	}
	if !classification.FullSpan {
		// The rule is a root starting at or before the first non-padding
		// byte and ending at len(source); see the FullSpan definition
		// above and leadingPaddingEnd.
		firstNonPad := leadingPaddingEnd(source)
		classification.Reason = fmt.Sprintf("Go root spans bytes [%d,%d), want start at or before first non-padding byte %d (preceded only by Unicode whitespace or U+FEFF) and end %d", root.StartByte(), root.EndByte(), firstNonPad, len(source))
		return classification
	}
	if classification.RootHasError {
		classification.Reason = "Go root contains ERROR nodes"
		return classification
	}
	classification.Reason = "Go full parse was not accepted as a clean full-span tree"
	return classification
}

func (m *perfScanLangMeasurer) measureFull(src []byte) (*perfScanFileAxis, *perfScanFileClassification) {
	out := &perfScanFileAxis{Status: perfScanStatusOK}
	var classification *perfScanFileClassification
	var goSamples, cSamples []int64

	cOK := m.staticAdmissionStatus == ""
	if !cOK {
		out.Status = m.staticAdmissionStatus
		out.Detail = m.staticAdmissionDetail
		if m.staticAdmissionStop != nil {
			perfScanRecordStop(out, m.staticAdmissionStop)
		} else if staticCTimeoutStatus(m.staticAdmissionStatus) {
			perfScanRecordStop(out, &perfScanStop{Class: perfScanStopCTimeout, Implementation: "c", Phase: "oracle_admission", Attempt: 1, Detail: m.staticAdmissionDetail})
		}
	}
	measureStatic := func() {
		if !cOK || m.staticC == nil {
			return
		}
		m.checkpoint(perfScanAxisFull, "c", "static_sidecar", 1)
		measurement := m.staticC.measure(src, perfScanAxisFull, m.cfg.Warmup, m.cfg.Reps, m.budget)
		if measurement.Status != perfScanStatusOK {
			cOK = false
			if out.Status == perfScanStatusOK {
				out.Status = measurement.Status
			}
			out.Detail = strings.TrimSpace(out.Detail + " " + measurement.Detail)
			if staticCTimeoutStatus(measurement.Status) {
				perfScanRecordStop(out, &perfScanStop{Class: perfScanStopCTimeout, Implementation: "c", Phase: "static_sidecar", Attempt: 1, Detail: measurement.Detail})
			}
			return
		}
		cSamples = append(cSamples, measurement.Samples...)
	}
	if m.staticC != nil && m.staticCFirst {
		measureStatic()
	}

	goOK := true
	var goDetail string
	for i := 0; i < m.cfg.Warmup; i++ {
		m.checkpoint(perfScanAxisFull, "go", "warmup", i+1)
		keepTree := i == 0
		tree, att := m.attemptGoFull(src, keepTree)
		if i == 0 {
			classification = perfScanClassifyGoFull(tree, att, src)
		}
		releaseGoTree(tree)
		if att.status != "" {
			goOK = false
			if out.Status == perfScanStatusOK {
				out.Status = att.status
			}
			goDetail = att.detail
			perfScanRecordAttemptStop(out, att, "warmup", i+1)
			break
		}
	}
	if m.staticC == nil {
		for i := 0; i < m.cfg.Warmup; i++ {
			m.checkpoint(perfScanAxisFull, "c", "warmup", i+1)
			_, att := m.attemptCFull(src, nil, false)
			if att.status != "" {
				cOK = false
				if out.Status == perfScanStatusOK {
					out.Status = att.status
				}
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "warmup", i+1)
				break
			}
		}
	}

	for i := 0; i < m.cfg.Reps; i++ {
		if goOK {
			m.checkpoint(perfScanAxisFull, "go", "rep", i+1)
			_, att := m.attemptGoFull(src, false)
			if att.status != "" {
				goOK = false
				if out.Status == perfScanStatusOK {
					out.Status = att.status
				}
				goDetail = att.detail
				perfScanRecordAttemptStop(out, att, "rep", i+1)
			} else {
				goSamples = append(goSamples, att.ns)
			}
		}
		if cOK && m.staticC == nil {
			m.checkpoint(perfScanAxisFull, "c", "rep", i+1)
			_, att := m.attemptCFull(src, nil, false)
			if att.status != "" {
				cOK = false
				if out.Status == perfScanStatusOK {
					out.Status = att.status
				}
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "rep", i+1)
			} else {
				cSamples = append(cSamples, att.ns)
			}
		}
	}
	if m.staticC != nil && !m.staticCFirst {
		measureStatic()
	}
	// With warmup=0, classify after the timed samples so the classification
	// probe cannot warm parser caches or otherwise alter the requested timing
	// protocol. Its elapsed time is deliberately discarded.
	if m.cfg.Warmup == 0 {
		m.checkpoint(perfScanAxisFull, "go", "classify", 1)
		tree, att := m.attemptGoFull(src, true)
		classification = perfScanClassifyGoFull(tree, att, src)
		releaseGoTree(tree)
	}
	if goDetail != "" {
		out.Detail = strings.TrimSpace(goDetail + " " + out.Detail)
	}
	perfScanFillAxis(out, goSamples, cSamples, goOK, cOK, m.budget)
	return out, classification
}

// perfScanReplaceOwnedHandle releases the superseded handle exactly once and
// returns the newly acquired replacement. The replacement may alias the
// current handle (an unchanged incremental reparse retains the same tree
// with an extra owned reference), so ownership moves regardless of pointer
// equality. Callers invoke it only after a successful acquisition; a failed
// acquisition keeps the current handle for its final release.
func perfScanReplaceOwnedHandle[T any](current, next *T, release func(*T)) *T {
	release(current)
	return next
}

func (m *perfScanLangMeasurer) measureNoEdit(src []byte) *perfScanFileAxis {
	out := &perfScanFileAxis{Status: perfScanStatusOK}

	goRelease := m.releaseGo
	if goRelease == nil {
		goRelease = releaseGoTree
	}

	// Go side: base full parse (untimed sample), then timed no-edit reparses.
	m.checkpoint(perfScanAxisNoEdit, "go", "base", 1)
	goTree, baseAtt := m.goAttemptFull(src, true)
	goOK := baseAtt.status == ""
	var goSamples []int64
	if !goOK {
		out.Status = baseAtt.status
		out.Detail = "base full parse: " + baseAtt.detail
		perfScanRecordAttemptStop(out, baseAtt, "base", 1)
	} else {
		for i := 0; i < m.cfg.Reps; i++ {
			m.checkpoint(perfScanAxisNoEdit, "go", "rep", i+1)
			newTree, att := m.goAttemptIncremental(src, goTree, true)
			if att.status != "" {
				goOK = false
				out.Status = att.status
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "rep", i+1)
				break
			}
			goSamples = append(goSamples, att.ns)
			goTree = perfScanReplaceOwnedHandle(goTree, newTree, goRelease)
		}
	}
	goRelease(goTree)

	// C side: base full parse, then timed no-edit reparses with the old tree.
	m.checkpoint(perfScanAxisNoEdit, "c", "base", 1)
	cTree, cBaseAtt := m.cAttempt(src, nil, true)
	cOK := cBaseAtt.status == ""
	var cSamples []int64
	if !cOK {
		if out.Status == perfScanStatusOK {
			out.Status = cBaseAtt.status
		}
		out.Detail = strings.TrimSpace(out.Detail + " C base: " + cBaseAtt.detail)
		perfScanRecordAttemptStop(out, cBaseAtt, "base", 1)
	} else {
		for i := 0; i < m.cfg.Reps; i++ {
			m.checkpoint(perfScanAxisNoEdit, "c", "rep", i+1)
			newTree, att := m.cAttempt(src, cTree, true)
			if att.status != "" {
				cOK = false
				if out.Status == perfScanStatusOK {
					out.Status = att.status
				}
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "rep", i+1)
				break
			}
			cSamples = append(cSamples, att.ns)
			if newTree != cTree {
				cTree.Close()
			}
			cTree = newTree
		}
	}
	if cTree != nil {
		cTree.Close()
	}

	perfScanFillAxis(out, goSamples, cSamples, goOK, cOK, m.budget)
	return out
}

func (m *perfScanLangMeasurer) measureEdit(src []byte) *perfScanFileAxis {
	out := &perfScanFileAxis{Status: perfScanStatusOK}
	tc := m.benchCase(src)

	// Defensive, like measureNoEdit: with the real engine an edited
	// reparse always returns a new tree, so an unconditional release
	// changes nothing today. It keeps handle accounting correct if a
	// retained same-pointer result ever appears here (the fake-pointer
	// test below covers that case).
	goRelease := m.releaseGo
	if goRelease == nil {
		goRelease = releaseGoTree
	}

	editCase, ok := m.findEditCase(tc)
	if !ok {
		out.Status = "no_edit_site"
		out.Detail = "no verified single-byte replacement site"
		return out
	}

	// Go side.
	goSrc := append([]byte(nil), src...)
	m.checkpoint(perfScanAxisEdit, "go", "base", 1)
	goTree, baseAtt := m.goAttemptFull(goSrc, true)
	goOK := baseAtt.status == ""
	var goSamples []int64
	if !goOK {
		out.Status = baseAtt.status
		out.Detail = "base full parse: " + baseAtt.detail
		perfScanRecordAttemptStop(out, baseAtt, "base", 1)
	} else {
		for i := 0; i < m.cfg.Reps; i++ {
			m.checkpoint(perfScanAxisEdit, "go", "tree_edit", i+1)
			toggleRealCorpusEditByte(goSrc, editCase)
			goTree.Edit(editCase.goEdit)
			m.checkpoint(perfScanAxisEdit, "go", "rep", i+1)
			newTree, att := m.goAttemptIncremental(goSrc, goTree, true)
			if att.status != "" {
				goOK = false
				out.Status = att.status
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "rep", i+1)
				break
			}
			goSamples = append(goSamples, att.ns)
			goTree = perfScanReplaceOwnedHandle(goTree, newTree, goRelease)
		}
	}
	goRelease(goTree)

	// C side.
	cSrc := append([]byte(nil), src...)
	m.checkpoint(perfScanAxisEdit, "c", "base", 1)
	cTree, cBaseAtt := m.cAttempt(cSrc, nil, true)
	cOK := cBaseAtt.status == ""
	var cSamples []int64
	if !cOK {
		if out.Status == perfScanStatusOK {
			out.Status = cBaseAtt.status
		}
		out.Detail = strings.TrimSpace(out.Detail + " C base: " + cBaseAtt.detail)
		perfScanRecordAttemptStop(out, cBaseAtt, "base", 1)
	} else {
		cState := realCorpusCIncrementalState{tc: editCase, src: cSrc, tree: cTree}
		for i := 0; i < m.cfg.Reps; i++ {
			m.checkpoint(perfScanAxisEdit, "c", "tree_edit", i+1)
			toggleRealCorpusEditByte(cState.src, cState.tc)
			cState.tree.Edit(&cState.tc.cEdit)
			m.checkpoint(perfScanAxisEdit, "c", "rep", i+1)
			newTree, att := m.cAttempt(cState.src, cState.tree, true)
			if att.status != "" {
				cOK = false
				if out.Status == perfScanStatusOK {
					out.Status = att.status
				}
				out.Detail = strings.TrimSpace(out.Detail + " " + att.detail)
				perfScanRecordAttemptStop(out, att, "rep", i+1)
				break
			}
			cSamples = append(cSamples, att.ns)
			if newTree != cState.tree {
				cState.tree.Close()
			}
			cState.tree = newTree
		}
		cTree = cState.tree
	}
	if cTree != nil {
		cTree.Close()
	}

	perfScanFillAxis(out, goSamples, cSamples, goOK, cOK, m.budget)
	if out.Status == perfScanStatusOK {
		out.Detail = strings.TrimSpace("edit=" + editCase.label + " " + out.Detail)
	}
	return out
}

// findEditCase picks the first single-byte replacement candidate whose
// incremental reparse completes on both parsers. Structural parity of the
// incremental result is NOT verified here (timing-grade, not
// correctness-grade; the parity suites own correctness).
func (m *perfScanLangMeasurer) findEditCase(tc realCorpusBenchmarkCase) (realCorpusIncrementalCase, bool) {
	tried := 0
	for _, candidate := range incrementalEditCandidates(tc.source) {
		if candidate.oldEnd != candidate.start+1 || len(candidate.replacement) != 1 {
			continue
		}
		if m.editMax > 0 && tried >= m.editMax {
			break
		}
		tried++
		editCase := makeRealCorpusIncrementalCase(tc, candidate)
		edited := applyEditCandidate(tc.source, candidate)

		m.checkpoint(perfScanAxisEdit, "go", "select_base", tried)
		goTree, baseAtt := m.goAttemptFull(tc.source, true)
		if baseAtt.status != "" {
			return realCorpusIncrementalCase{}, false
		}
		m.checkpoint(perfScanAxisEdit, "go", "select_tree_edit", tried)
		goTree.Edit(editCase.goEdit)
		m.checkpoint(perfScanAxisEdit, "go", "select_incremental", tried)
		goIncr, goAtt := m.goAttemptIncremental(edited, goTree, true)
		releaseGoTree(goTree)
		goOK := goAtt.status == ""
		releaseGoTree(goIncr)

		m.checkpoint(perfScanAxisEdit, "c", "select_base", tried)
		cTree, cBaseAtt := m.cAttempt(tc.source, nil, true)
		if cBaseAtt.status != "" {
			return realCorpusIncrementalCase{}, false
		}
		m.checkpoint(perfScanAxisEdit, "c", "select_tree_edit", tried)
		cTree.Edit(&editCase.cEdit)
		m.checkpoint(perfScanAxisEdit, "c", "select_incremental", tried)
		cIncr, cAtt := m.cAttempt(edited, cTree, true)
		cTree.Close()
		cOK := cAtt.status == ""
		if cIncr != nil {
			cIncr.Close()
		}

		if goOK && cOK {
			return editCase, true
		}
	}
	return realCorpusIncrementalCase{}, false
}

// perfScanFillAxis computes medians, ratio, and verdict. When the Go side hit
// the per-file budget the ratio is reported as a lower bound computed from the
// budget, which is how cliffs are surfaced without hanging the sweep.
func perfScanFillAxis(out *perfScanFileAxis, goSamples, cSamples []int64, goOK, cOK bool, budget time.Duration) {
	if len(goSamples) > 0 {
		out.GoMedianNs = perfScanMedianNs(goSamples)
		out.GoMinNs, out.GoMaxNs = perfScanMinMaxNs(goSamples)
	}
	if len(cSamples) > 0 {
		out.CMedianNs = perfScanMedianNs(cSamples)
		out.CMinNs, out.CMaxNs = perfScanMinMaxNs(cSamples)
	}
	switch {
	case goOK && cOK && out.GoMedianNs > 0 && out.CMedianNs > 0:
		out.Ratio = float64(out.GoMedianNs) / float64(out.CMedianNs)
		out.Verdict = perfScanVerdictBucket(out.Ratio)
	case !goOK && strings.HasPrefix(out.Status, "go_timeout") && out.CMedianNs > 0:
		out.Ratio = float64(budget.Nanoseconds()) / float64(out.CMedianNs)
		out.RatioIsLowerBound = true
		out.Verdict = perfScanVerdictBucket(out.Ratio)
	default:
		out.Verdict = perfScanBucketNoData
	}
}

func perfScanAggregateLanguage(row *perfScanLanguage, cfg perfScanConfig) {
	worst := perfScanBucketNoData
	for _, axis := range cfg.Axes {
		agg := &perfScanLangAxis{Verdict: perfScanBucketNoData}
		var ratios []float64
		for _, file := range row.Files {
			fa, ok := file.Axes[axis]
			if !ok || fa == nil {
				continue
			}
			if fa.Status == "go_timeout" {
				agg.GoTimeouts++
			}
			if perfScanIsGoStop(fa.Stop) {
				agg.GoStops++
			}
			if fa.Verdict == perfScanBucketCliff || (fa.RatioIsLowerBound && fa.Ratio > perfScanHardFullRatio) || perfScanIsGoStop(fa.Stop) {
				agg.Cliffs++
			}
			if fa.Status == perfScanStatusOK && fa.GoMedianNs > 0 && fa.CMedianNs > 0 {
				agg.FilesOK++
				agg.GoTotalNs += fa.GoMedianNs
				agg.CTotalNs += fa.CMedianNs
				ratios = append(ratios, fa.Ratio)
			}
		}
		if agg.CTotalNs > 0 {
			agg.RatioByTotal = float64(agg.GoTotalNs) / float64(agg.CTotalNs)
		}
		agg.RatioMedianOfFiles = perfScanMedianFloat(ratios)
		switch {
		case agg.Cliffs > 0:
			agg.Verdict = perfScanBucketCliff
		case agg.RatioByTotal > 0:
			agg.Verdict = perfScanVerdictBucket(agg.RatioByTotal)
		}
		row.Axes[axis] = agg
		if axis == perfScanAxisFull {
			worst = agg.Verdict
		}
	}
	// Language verdict: primary axis is full parse; any cliff anywhere escalates.
	for _, agg := range row.Axes {
		if agg.Cliffs > 0 {
			worst = perfScanBucketCliff
		}
	}
	row.Verdict = worst
	perfScanAggregateCleanErrorSplit(row)
}

func perfScanAggregateCleanErrorSplit(row *perfScanLanguage) {
	if row == nil {
		return
	}
	split := &perfScanCleanErrorSplit{}
	var cleanRatios, errorRatios []float64
	for _, file := range row.Files {
		if file == nil || file.Classification == nil {
			continue
		}
		split.ClassifiedFiles++
		timing := &split.Error
		ratios := &errorRatios
		if file.Classification.Class == perfScanClassClean {
			timing = &split.Clean
			ratios = &cleanRatios
		} else if file.Classification.Class == perfScanClassStopped {
			split.StoppedFiles++
		}
		timing.Files++
		full := file.Axes[perfScanAxisFull]
		if full == nil || full.Status != perfScanStatusOK || full.GoMedianNs <= 0 || full.CMedianNs <= 0 {
			continue
		}
		timing.FilesOK++
		timing.GoTotalNs += full.GoMedianNs
		timing.CTotalNs += full.CMedianNs
		*ratios = append(*ratios, float64(full.GoMedianNs)/float64(full.CMedianNs))
	}
	if split.ClassifiedFiles == 0 {
		return
	}
	if split.Clean.CTotalNs > 0 {
		split.Clean.RatioByTotal = float64(split.Clean.GoTotalNs) / float64(split.Clean.CTotalNs)
	}
	if split.Error.CTotalNs > 0 {
		split.Error.RatioByTotal = float64(split.Error.GoTotalNs) / float64(split.Error.CTotalNs)
	}
	split.Clean.RatioMedianOfFiles = perfScanMedianFloat(cleanRatios)
	split.Error.RatioMedianOfFiles = perfScanMedianFloat(errorRatios)
	split.ErrorShare = float64(split.Error.Files) / float64(split.ClassifiedFiles)
	row.FullParseSplit = split
}

// ---------------------------------------------------------------------------
// Sweep driver.
// ---------------------------------------------------------------------------

// TestPerfScanSweep runs the per-language measurement as isolated subprocesses
// (hard wall-clock kill per language) and merges the per-language fragments
// into perf_scan scoreboard artifacts (scoreboard.json + scoreboard.md).
func TestPerfScanSweep(t *testing.T) {
	if !perfScanGateEnabled() {
		t.Skipf("set %s=1 to run the perf scan sweep", perfScanEnvGate)
	}
	if strings.TrimSpace(os.Getenv(perfScanEnvLang)) != "" {
		t.Skipf("%s is set; refusing to sweep inside a child invocation", perfScanEnvLang)
	}
	cfg := perfScanLoadConfig()
	if err := perfScanValidateExecutionMode(cfg); err != nil {
		t.Fatalf("perf scan execution mode: %v", err)
	}
	if cfg.HardGate && cfg.CgoAdmissionRSSMB <= 0 {
		t.Fatalf("hard-gate scans require %s > 0", perfScanEnvCgoRSSMB)
	}
	provenance, err := perfScanRepositoryProvenance(cfg.HardGate)
	if err != nil {
		t.Fatalf("repository provenance: %v", err)
	}
	lockEntries, corpusCoverage, err := perfScanPrepareCorpusLock(&cfg)
	if err != nil {
		t.Fatalf("prepare authenticated corpus lock: %v", err)
	}

	outDir := strings.TrimSpace(os.Getenv(perfScanEnvOut))
	if outDir == "" {
		outDir = filepath.Join("perf_scan", "out", "scan_"+time.Now().UTC().Format("20060102T150405Z"))
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		t.Fatalf("resolve out dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(absOut, "langs"), 0o755); err != nil {
		t.Fatalf("create out dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(absOut, "logs"), 0o755); err != nil {
		t.Fatalf("create log dir: %v", err)
	}

	langs := perfScanSweepLanguages(t, cfg, lockEntries)
	if len(langs) == 0 {
		t.Fatalf("no languages selected: set %s or provide a corpus root with per-language dirs", perfScanEnvLangs)
	}
	corpusCoverage = perfScanFinalizeCorpusCoverage(corpusCoverage, lockEntries, langs)
	t.Logf("perf scan sweep: %d language(s): %s", len(langs), strings.Join(langs, ","))
	t.Logf("perf scan out dir: %s", absOut)

	board := &perfScanScoreboard{
		Schema:      perfScanSchema,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		GitRevision: provenance.Revision,
		GitClean:    provenance.Clean,
		Config:      cfg,
		Corpus:      corpusCoverage,
		Summary:     map[string]int{},
		Host: perfScanHost{
			Hostname:     perfScanHostname(),
			GOOS:         runtime.GOOS,
			GOARCH:       runtime.GOARCH,
			NumCPU:       runtime.NumCPU(),
			GOMAXPROCS:   runtime.GOMAXPROCS(0),
			GoVersion:    runtime.Version(),
			LoadavgStart: perfScanReadLoadavg(),
		},
	}
	if cfg.Contended {
		board.Notes = append(board.Notes,
			"CONTENDED RUN — smoke-only numbers; box had concurrent load ("+cfg.ContendedNote+"). Re-run on a quiet box for authoritative ratios.")
	}

	inProcess := cfg.ExecutionMode == perfScanExecutionInProcess
	for _, lang := range langs {
		var row *perfScanLanguage
		if inProcess {
			row = perfScanMeasureLanguage(t, lang, cfg, nil)
		} else {
			row = perfScanRunLanguageSubprocess(t, lang, cfg, absOut)
		}
		board.Languages = append(board.Languages, row)
		board.Summary[row.Verdict]++
		t.Logf("  %-14s status=%-14s verdict=%-9s files=%d/%d elapsed=%dms peak_rss=%s %s",
			lang, row.Status, row.Verdict, row.FilesMeasured, row.FilesSelected, row.ElapsedMS, perfScanFmtRSS(row.PeakRSSBytes), row.Detail)
	}
	oracleIdentity, oracleErr := perfScanOracleBoardFromRows(board.Languages)
	if oracleErr != nil {
		board.Notes = append(board.Notes, "STATIC C ORACLE IDENTITY FAILURE — "+oracleErr.Error())
	} else {
		board.Oracle = oracleIdentity
	}
	board.FullParseSplit = perfScanAggregateFleetCleanErrorSplit(board.Languages)
	board.Host.LoadavgEnd = perfScanReadLoadavg()
	if contended, note := perfScanContended(); contended {
		board.Config.Contended = true
		if board.Config.ContendedNote == "" {
			board.Config.ContendedNote = "end of run: " + note
		} else {
			board.Config.ContendedNote += "; end of run: " + note
		}
		board.Notes = append(board.Notes, "CONTENDED END OF RUN — measurements are not authoritative ("+note+").")
	}
	gate := perfScanEvaluateHardGate(board)
	board.Gate = &gate

	if err := perfScanWriteScoreboard(absOut, board); err != nil {
		t.Fatalf("write scoreboard: %v", err)
	}
	t.Logf("scoreboard: %s", filepath.Join(absOut, "scoreboard.json"))
	t.Logf("scoreboard: %s", filepath.Join(absOut, "scoreboard.md"))
	if cfg.HardGate && gate.Status != perfScanGatePass {
		t.Errorf("hard zero-cliff gate failed: %d finding(s), %d/%d full files evaluated; scoreboard: %s",
			len(gate.Failures), gate.FullFilesEvaluated, gate.FilesExpected, filepath.Join(absOut, "scoreboard.json"))
	}
}

func perfScanSweepLanguages(t *testing.T, cfg perfScanConfig, lockEntries map[string]realCorpusBenchmarkLockEntry) []string {
	if len(cfg.Languages) > 0 {
		return append([]string(nil), cfg.Languages...)
	}
	if cfg.RequireFleet && len(lockEntries) > 0 {
		out := make([]string, 0, len(lockEntries))
		for lang := range lockEntries {
			out = append(out, lang)
		}
		sort.Strings(out)
		return out
	}
	entries, err := os.ReadDir(cfg.CorpusRoot)
	if err != nil {
		t.Fatalf("read corpus root %s: %v (set %s)", cfg.CorpusRoot, err, perfScanEnvCorpusRoot)
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, ok := parityEntriesByName[name]; !ok {
			continue
		}
		if parityLanguageExcluded(name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func perfScanRunLanguageSubprocess(t *testing.T, lang string, cfg perfScanConfig, absOut string) *perfScanLanguage {
	t.Helper()
	langTimeout := time.Duration(cfg.LangTimeoutMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), langTimeout)
	defer cancel()

	self := os.Args[0]
	if !filepath.IsAbs(self) {
		if abs, err := filepath.Abs(self); err == nil {
			self = abs
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	logPath := filepath.Join(absOut, "logs", paritySafeName(lang)+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create %s: %v", logPath, err)
	}
	defer logFile.Close()

	cmd := exec.CommandContext(ctx, self,
		"-test.run=^TestPerfScanLanguage$",
		"-test.timeout=0",
		"-test.v=true",
	)
	cmd.Dir = cwd
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	runID := perfScanNewChildRunID(lang)
	cmd.Env = perfScanMergeEnv(os.Environ(), map[string]string{
		perfScanEnvGate:       "1",
		perfScanEnvLang:       lang,
		perfScanEnvOut:        absOut,
		perfScanEnvChildRunID: runID,
	})

	start := time.Now()
	runErr, childStop, peakRSSBytes := perfScanRunChild(ctx, cmd, cfg.ChildRSSMB)
	elapsed := time.Since(start)

	fragment, fragErr := perfScanReadLangFragmentForRun(absOut, lang, runID)
	return perfScanResolveChildFragment(lang, cfg, runID, fragment, fragErr, runErr, childStop, peakRSSBytes, elapsed.Milliseconds(), langTimeout, perfScanLogTail(logPath, 3))
}

// perfScanResolveChildFragment adjudicates one child invocation's fragment.
// A fragment is successful evidence only when it is bound to this invocation
// (run identifier, language, and configuration digest), the child exited
// successfully with no structured stop, and the fragment reports completion.
// Partial results from the current child are preserved with an unsuccessful
// status; a fragment from any other invocation is rejected outright.
func perfScanResolveChildFragment(lang string, cfg perfScanConfig, runID string, fragment *perfScanLanguage, fragErr error, runErr error, childStop *perfScanStop, peakRSSBytes int64, elapsedMS int64, langTimeout time.Duration, logTail string) *perfScanLanguage {
	expectedDigest := perfScanConfigDigest(cfg)
	identityOK := fragment != nil && runID != "" &&
		fragment.ChildRunID == runID && fragment.Language == lang && fragment.ConfigDigest == expectedDigest
	timedOut := childStop != nil && childStop.Class == perfScanStopWallTimeout

	if identityOK {
		fragment.PeakRSSBytes = peakRSSBytes
		if childStop != nil {
			childStop = perfScanStopWithActiveAttempt(childStop, fragment)
			fragment.Stop = childStop
		}
		if runErr == nil && childStop == nil && fragment.Status == perfScanStatusOK {
			return fragment
		}
		if timedOut {
			fragment.Status = "lang_timeout"
			fragment.Detail = strings.TrimSpace(fmt.Sprintf(
				"killed after %s (per-language hard timeout); partial results for %d file(s). %s",
				langTimeout, fragment.FilesMeasured, fragment.Detail))
			fragment.ElapsedMS = elapsedMS
			perfScanAggregateLanguage(fragment, cfg)
			if fragment.Verdict == perfScanBucketNoData {
				fragment.Verdict = perfScanBucketCliff
			}
			return fragment
		}
		if runErr != nil || childStop != nil {
			stopDetail := fmt.Sprintf("%v", runErr)
			if childStop != nil {
				stopDetail = childStop.Detail
			}
			if fragment.Status == perfScanStatusOK || fragment.Status == perfScanStatusRunning {
				fragment.Status = perfScanLanguageStopStatus(childStop)
				fragment.Detail = strings.TrimSpace(fmt.Sprintf("child failed (%s); partial results preserved. %s", stopDetail, fragment.Detail))
				perfScanAggregateLanguage(fragment, cfg)
			} else {
				fragment.Notes = append(fragment.Notes, "child exited with error: "+stopDetail)
			}
			return fragment
		}
		if fragment.Status == perfScanStatusRunning {
			fragment.Status = perfScanLanguageStopStatus(childStop)
			fragment.Detail = strings.TrimSpace(fmt.Sprintf("child fragment incomplete (status=%s); partial results preserved. %s", perfScanStatusRunning, fragment.Detail))
			perfScanAggregateLanguage(fragment, cfg)
		}
		return fragment
	}

	status := "error"
	detail := fmt.Sprintf("child produced no fragment (%v)", runErr)
	if timedOut {
		status = "lang_timeout"
		detail = fmt.Sprintf("killed after %s before any file completed", langTimeout)
	} else if childStop != nil {
		status = perfScanLanguageStopStatus(childStop)
		detail = childStop.Detail + " before any file completed"
	} else if fragErr != nil && runErr == nil {
		detail = fmt.Sprintf("fragment read failed: %v", fragErr)
	}
	if fragment != nil {
		detail = fmt.Sprintf(
			"child fragment identity mismatch (run=%q language=%q config_digest=%q, want run=%q language=%q config_digest=%q); rejecting fragment: %s",
			fragment.ChildRunID, fragment.Language, fragment.ConfigDigest, runID, lang, expectedDigest, detail)
	}
	if logTail != "" {
		detail += " | log: " + logTail
	}
	return &perfScanLanguage{
		Language:     lang,
		ChildRunID:   runID,
		ConfigDigest: expectedDigest,
		Status:       status,
		Detail:       detail,
		Verdict:      perfScanBucketNoData,
		ElapsedMS:    elapsedMS,
		PeakRSSBytes: peakRSSBytes,
		Stop:         childStop,
	}
}

func perfScanRunChild(ctx context.Context, cmd *exec.Cmd, rssLimitMB int) (error, *perfScanStop, int64) {
	if err := perfScanConfigureChildProcessGroup(cmd); err != nil {
		return err, nil, 0
	}
	return perfScanRunManagedChild(
		ctx,
		cmd,
		rssLimitMB,
		func() error { return perfScanKillChildProcessGroup(cmd) },
		"language subprocess exceeded hard wall timeout",
		true,
	)
}

// perfScanRunDirectChild keeps the nested child in the language process
// group. The outer language stop therefore still kills the complete process
// tree. This child must not start descendants.
func perfScanRunDirectChild(ctx context.Context, cmd *exec.Cmd, rssLimitMB int) (error, *perfScanStop, int64) {
	if cmd == nil {
		return fmt.Errorf("direct subprocess command is nil"), nil, 0
	}
	return perfScanRunManagedChild(
		ctx,
		cmd,
		rssLimitMB,
		func() error {
			if cmd.Process == nil {
				return os.ErrProcessDone
			}
			return cmd.Process.Kill()
		},
		"cgo oracle admission subprocess exceeded hard wall timeout",
		// Linux can retain the fork parent's high-water mark across exec.
		// Live polling gives this nested child an independent peak.
		false,
	)
}

func perfScanRunManagedChild(
	ctx context.Context,
	cmd *exec.Cmd,
	rssLimitMB int,
	kill func() error,
	wallDetail string,
	includeProcessStatePeak bool,
) (error, *perfScanStop, int64) {
	if rssLimitMB <= 0 {
		err := cmd.Run()
		peakRSSBytes := int64(0)
		if includeProcessStatePeak {
			peakRSSBytes, _ = perfScanProcessStateMaxRSSBytes(cmd.ProcessState)
		}
		return err, perfScanChildExitStop(ctx, err, wallDetail), peakRSSBytes
	}
	if err := cmd.Start(); err != nil {
		return err, nil, 0
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	// This knob is for containment probes, not authoritative timing runs; keep
	// the poll tight so a fast RSS climb is stopped before the container OOMs.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	limitBytes := int64(rssLimitMB) << 20
	peakRSSBytes := int64(0)
	finish := func(err error, stop *perfScanStop) (error, *perfScanStop, int64) {
		if includeProcessStatePeak {
			if finalPeak, ok := perfScanProcessStateMaxRSSBytes(cmd.ProcessState); ok && finalPeak > peakRSSBytes {
				peakRSSBytes = finalPeak
			}
		}
		return err, stop, peakRSSBytes
	}
	checkRSS := func() (bool, *perfScanStop) {
		if cmd.Process == nil {
			return false, nil
		}
		rssBytes, ok := perfScanProcessRSSBytes(cmd.Process.Pid)
		if !ok {
			return false, nil
		}
		if rssBytes > peakRSSBytes {
			peakRSSBytes = rssBytes
		}
		if rssBytes < limitBytes {
			return false, nil
		}
		detail := fmt.Sprintf("child rss exceeded %d MiB limit (rss=%d MiB)",
			rssLimitMB, (rssBytes+(1<<20)-1)>>20)
		return true, &perfScanStop{Class: perfScanStopRSSLimit, Detail: detail}
	}
	for {
		select {
		case err := <-done:
			return finish(err, perfScanChildExitStop(ctx, err, wallDetail))
		default:
		}
		if shouldKill, stop := checkRSS(); shouldKill {
			_ = kill()
			return finish(<-done, stop)
		}
		select {
		case err := <-done:
			return finish(err, perfScanChildExitStop(ctx, err, wallDetail))
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = kill()
			}
			return finish(<-done, &perfScanStop{Class: perfScanStopWallTimeout, Detail: wallDetail})
		case <-ticker.C:
		}
	}
}

func perfScanConfigureChildProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil {
		return fmt.Errorf("language subprocess command is nil")
	}
	if cmd.Process != nil {
		return fmt.Errorf("language subprocess already started")
	}
	attr := syscall.SysProcAttr{}
	if cmd.SysProcAttr != nil {
		attr = *cmd.SysProcAttr
	}
	attr.Setpgid = true
	cmd.SysProcAttr = &attr
	cmd.Cancel = func() error {
		err := perfScanKillChildProcessGroup(cmd)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

func perfScanKillChildProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	// Setpgid makes the direct child's PID the process-group ID. A negative
	// target kills the child and every compiler/oracle descendant before Wait
	// reaps the direct child.
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func perfScanChildExitStop(ctx context.Context, err error, wallDetail string) *perfScanStop {
	if ctx != nil && ctx.Err() == context.DeadlineExceeded {
		return &perfScanStop{Class: perfScanStopWallTimeout, Detail: wallDetail}
	}
	return perfScanUnexpectedChildStop(err)
}

func perfScanUnexpectedChildStop(err error) *perfScanStop {
	if err == nil {
		return nil
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return nil
	}
	waitStatus, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !waitStatus.Signaled() {
		return nil
	}
	signal := waitStatus.Signal()
	class := perfScanStopProcessSignal
	if signal == syscall.SIGKILL {
		class = perfScanStopOOMOrKill
	}
	return &perfScanStop{
		Class:  class,
		Reason: signal.String(),
		Detail: fmt.Sprintf("language subprocess terminated by %s", signal),
	}
}

func perfScanStopWithActiveAttempt(stop *perfScanStop, row *perfScanLanguage) *perfScanStop {
	if stop == nil || row == nil {
		return stop
	}
	out := *stop
	out.Implementation = row.ActiveImpl
	out.Phase = row.ActivePhase
	if row.ActiveAttempt != nil {
		out.Attempt = *row.ActiveAttempt
	}
	return &out
}

func perfScanLanguageStopStatus(stop *perfScanStop) string {
	if stop == nil {
		return "error"
	}
	switch stop.Class {
	case perfScanStopWallTimeout:
		return "lang_timeout"
	case perfScanStopRSSLimit:
		return "rss_limit"
	case perfScanStopOOMOrKill:
		return "oom_or_kill"
	case perfScanStopProcessSignal:
		return "process_signal"
	default:
		return "error"
	}
}

func perfScanProcessRSSBytes(pid int) (int64, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, false
	}
	return perfScanParseStatusRSSBytes(string(data))
}

func perfScanProcessStateMaxRSSBytes(state *os.ProcessState) (int64, bool) {
	if state == nil {
		return 0, false
	}
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok || usage.Maxrss <= 0 {
		return 0, false
	}
	if runtime.GOOS == "darwin" {
		return usage.Maxrss, true
	}
	return usage.Maxrss * 1024, true
}

func perfScanParseStatusRSSBytes(status string) (int64, bool) {
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		kib, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kib < 0 {
			return 0, false
		}
		return kib * 1024, true
	}
	return 0, false
}

func TestPerfScanRunChildKillsDescendantProcessGroupOnWallStop(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "descendant.pid")
	markerPath := filepath.Join(dir, "descendant-survived")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	script := fmt.Sprintf("(sleep 0.4; touch %q) & echo $! > %q; wait", markerPath, pidPath)
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	err, stop, peakRSSBytes := perfScanRunChild(ctx, cmd, 0)
	if err == nil || stop == nil || stop.Class != perfScanStopWallTimeout {
		t.Fatalf("wall-stopped child err=%v stop=%+v", err, stop)
	}
	if peakRSSBytes <= 0 {
		t.Fatalf("wall-stopped child peak RSS=%d", peakRSSBytes)
	}
	if _, statErr := os.Stat(pidPath); statErr != nil {
		t.Fatalf("descendant was not started before wall stop: %v", statErr)
	}
	time.Sleep(450 * time.Millisecond)
	if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
		t.Fatalf("descendant survived process-group kill: stat=%v", statErr)
	}
}

func TestPerfScanDirectRSSFixtureChild(t *testing.T) {
	if os.Getenv(perfScanEnvRSSFixture) != "1" {
		t.Skip("direct RSS fixture child")
	}
	memory := make([]byte, 64<<20)
	for i := 0; i < len(memory); i += 4096 {
		memory[i] = 1
	}
	time.Sleep(10 * time.Second)
	runtime.KeepAlive(memory)
}

func TestPerfScanRunDirectChildStopsAtRSSLimit(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self,
		"-test.run=^TestPerfScanDirectRSSFixtureChild$",
		"-test.timeout=0",
	)
	cmd.Env = perfScanMergeEnv(os.Environ(), map[string]string{perfScanEnvRSSFixture: "1"})
	runErr, stop, peakRSSBytes := perfScanRunDirectChild(ctx, cmd, 16)
	if runErr == nil || stop == nil || stop.Class != perfScanStopRSSLimit {
		t.Fatalf("direct RSS child err=%v stop=%+v", runErr, stop)
	}
	if peakRSSBytes < 16<<20 {
		t.Fatalf("direct RSS child peak=%d, want at least 16 MiB", peakRSSBytes)
	}
}

func perfScanReadLangFragment(outDir, lang string) (*perfScanLanguage, error) {
	return perfScanReadLangFragmentForRun(outDir, lang, "")
}

func perfScanReadLangFragmentForRun(outDir, lang, runID string) (*perfScanLanguage, error) {
	path := perfScanLangFragmentPath(outDir, lang, runID)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var row perfScanLanguage
	if err := json.Unmarshal(data, &row); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", path, err)
	}
	if row.Axes == nil {
		row.Axes = map[string]*perfScanLangAxis{}
	}
	return &row, nil
}

func perfScanMergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		if _, ok := overrides[key]; ok {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func perfScanLogTail(path string, lines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return ""
	}
	all := strings.Split(text, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, " / ")
}

func perfScanHostname() string {
	name, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return name
}

// ---------------------------------------------------------------------------
// Scoreboard rendering.
// ---------------------------------------------------------------------------

func perfScanWriteScoreboard(outDir string, board *perfScanScoreboard) error {
	return perfScanWriteScoreboardWithRename(outDir, board, os.Rename)
}

func perfScanWriteScoreboardWithRename(outDir string, board *perfScanScoreboard, rename func(string, string) error) error {
	data, err := json.MarshalIndent(board, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	markdownTemp, err := perfScanStageScoreboardFile(outDir, "scoreboard.md", []byte(perfScanRenderMarkdown(board)))
	if err != nil {
		return err
	}
	defer os.Remove(markdownTemp)
	jsonTemp, err := perfScanStageScoreboardFile(outDir, "scoreboard.json", append(data, '\n'))
	if err != nil {
		return err
	}
	defer os.Remove(jsonTemp)

	markdownPath := filepath.Join(outDir, "scoreboard.md")
	jsonPath := filepath.Join(outDir, "scoreboard.json")
	var markdownBackup string
	if info, statErr := os.Stat(markdownPath); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("existing %s is not a regular file", markdownPath)
		}
		backup, createErr := os.CreateTemp(outDir, ".scoreboard.md.backup-")
		if createErr != nil {
			return createErr
		}
		markdownBackup = backup.Name()
		if closeErr := backup.Close(); closeErr != nil {
			_ = os.Remove(markdownBackup)
			return closeErr
		}
		if removeErr := os.Remove(markdownBackup); removeErr != nil {
			return removeErr
		}
		if err := rename(markdownPath, markdownBackup); err != nil {
			return err
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	restoreMarkdown := func() error {
		_ = os.Remove(markdownPath)
		if markdownBackup != "" {
			if err := rename(markdownBackup, markdownPath); err != nil {
				return err
			}
			markdownBackup = ""
		}
		return nil
	}

	// Publish Markdown first and JSON last. scoreboard.json is the commit
	// marker; if that final rename fails, roll Markdown back before returning.
	if err := rename(markdownTemp, markdownPath); err != nil {
		if restoreErr := restoreMarkdown(); restoreErr != nil {
			return fmt.Errorf("publish markdown: %v (restore markdown: %v; recoverable backup: %s)", err, restoreErr, markdownBackup)
		}
		return err
	}
	if err := rename(jsonTemp, jsonPath); err != nil {
		if restoreErr := restoreMarkdown(); restoreErr != nil {
			return fmt.Errorf("publish JSON: %v (restore markdown: %v; recoverable backup: %s)", err, restoreErr, markdownBackup)
		}
		return err
	}
	if markdownBackup != "" {
		_ = os.Remove(markdownBackup)
		markdownBackup = ""
	}
	dir, err := os.Open(outDir)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func perfScanStageScoreboardFile(outDir, name string, data []byte) (tempPath string, err error) {
	file, err := os.CreateTemp(outDir, "."+name+".tmp-")
	if err != nil {
		return "", err
	}
	tempPath = file.Name()
	cleanupPath := tempPath
	defer func() {
		if err != nil {
			_ = file.Close()
			_ = os.Remove(cleanupPath)
		}
	}()
	if err = file.Chmod(0o644); err != nil {
		return "", err
	}
	if _, err = file.Write(data); err != nil {
		return "", err
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	return tempPath, nil
}

func perfScanFmtNs(ns int64) string {
	switch {
	case ns <= 0:
		return "-"
	case ns < 1_000_000:
		return fmt.Sprintf("%.1fµs", float64(ns)/1_000)
	case ns < 1_000_000_000:
		return fmt.Sprintf("%.2fms", float64(ns)/1_000_000)
	default:
		return fmt.Sprintf("%.2fs", float64(ns)/1_000_000_000)
	}
}

func perfScanFmtRSS(bytes int64) string {
	if bytes <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
}

func perfScanFmtRatio(agg *perfScanLangAxis) string {
	if agg == nil {
		return "-"
	}
	if agg.RatioByTotal <= 0 {
		if agg.Cliffs > 0 {
			return "cliff"
		}
		return "-"
	}
	s := fmt.Sprintf("%.2fx", agg.RatioByTotal)
	if agg.RatioMedianOfFiles > 0 {
		s += fmt.Sprintf(" (med %.2fx)", agg.RatioMedianOfFiles)
	}
	if agg.Cliffs > 0 {
		s += fmt.Sprintf(" +%d cliff", agg.Cliffs)
	}
	return s
}

func perfScanFmtClassRatio(agg perfScanClassTiming) string {
	if agg.RatioByTotal <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2fx", agg.RatioByTotal)
}

func perfScanFmtShare(share float64) string {
	return fmt.Sprintf("%.1f%%", share*100)
}

func perfScanRenderCleanErrorSplit(b *strings.Builder, rows []*perfScanLanguage) {
	hasSplit := false
	for _, row := range rows {
		if row.FullParseSplit != nil {
			hasSplit = true
			break
		}
	}
	if !hasSplit {
		return
	}
	fmt.Fprintf(b, "\n## Full-parse clean/error split\n\n")
	fmt.Fprintf(b, "`error` includes every non-clean file; `stopped` is the stopped subset. Only status=`ok` files contribute timing totals and ratios.\n\n")
	fmt.Fprintf(b, "| language | clean timed/files | clean Go | clean C | clean ratio | error timed/files | stopped | error Go | error C | error ratio | error share |\n")
	fmt.Fprintf(b, "|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, row := range rows {
		split := row.FullParseSplit
		if split == nil {
			continue
		}
		fmt.Fprintf(b, "| %s | %d/%d | %s | %s | %s | %d/%d | %d | %s | %s | %s | %s |\n",
			row.Language,
			split.Clean.FilesOK, split.Clean.Files,
			perfScanFmtNs(split.Clean.GoTotalNs), perfScanFmtNs(split.Clean.CTotalNs), perfScanFmtClassRatio(split.Clean),
			split.Error.FilesOK, split.Error.Files, split.StoppedFiles,
			perfScanFmtNs(split.Error.GoTotalNs), perfScanFmtNs(split.Error.CTotalNs), perfScanFmtClassRatio(split.Error),
			perfScanFmtShare(split.ErrorShare))
	}
}

func perfScanRenderNonCleanClassifications(b *strings.Builder, rows []*perfScanLanguage) {
	var lines []string
	for _, row := range rows {
		for _, file := range row.Files {
			if file.Classification == nil || file.Classification.Class == perfScanClassClean {
				continue
			}
			lines = append(lines, fmt.Sprintf("- **%s** `%s` class=%s status=%s — %s",
				row.Language, file.Path, file.Classification.Class, file.Classification.GoStatus, file.Classification.Reason))
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## Non-clean full-parse classifications\n\n")
	for _, line := range lines {
		fmt.Fprintf(b, "%s\n", line)
	}
}

func perfScanRenderMarkdown(board *perfScanScoreboard) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Go-vs-C real-corpus perf scoreboard\n\n")
	fmt.Fprintf(&b, "- schema: `%s` generated: %s\n", board.Schema, board.GeneratedAt)
	if board.GitRevision != "" {
		fmt.Fprintf(&b, "- measurement git revision: `%s`\n", board.GitRevision)
		fmt.Fprintf(&b, "- measurement git worktree clean: `%t`\n", board.GitClean)
	}
	if board.Reduction != nil {
		fmt.Fprintf(&b, "- reducer git revision: `%s`\n", board.Reduction.GitRevision)
		fmt.Fprintf(&b, "- reducer git worktree clean: `%t`\n", board.Reduction.GitClean)
	}
	fmt.Fprintf(&b, "- host: %s %s/%s cpus=%d gomaxprocs=%d %s\n",
		board.Host.Hostname, board.Host.GOOS, board.Host.GOARCH, board.Host.NumCPU, board.Host.GOMAXPROCS, board.Host.GoVersion)
	fmt.Fprintf(&b, "- loadavg start `%s` end `%s`\n", board.Host.LoadavgStart, board.Host.LoadavgEnd)
	fmt.Fprintf(&b, "- corpus: `%s` order=%s max_files=%d reps=%d warmup=%d file_budget=%dms axes=%s\n",
		board.Config.CorpusRoot, board.Config.Order, board.Config.MaxFiles,
		board.Config.Reps, board.Config.Warmup, board.Config.FileBudgetMS,
		strings.Join(board.Config.Axes, ","))
	fmt.Fprintf(&b, "- hard gate: `%t` require_fleet=`%t` max_full_ratio=`%.1fx` fast_full_ratio=`%.2fx`\n",
		board.Config.HardGate, board.Config.RequireFleet, perfScanHardFullRatio, perfScanFastFullRatio)
	if board.Corpus.LockSHA256 != "" {
		fmt.Fprintf(&b, "- corpus lock: `%s` sha256=`%s` languages=%d selected=%d\n",
			board.Corpus.LockPath, board.Corpus.LockSHA256, board.Corpus.LockLanguages, board.Corpus.SelectedLanguages)
	}
	if board.Oracle != nil {
		oracle := board.Oracle.Common
		fmt.Fprintf(&b, "- C oracle: `%s@%s` binding_commit=`%s`, upstream runtime `%s@%s` commit=`%s`, flags=`%s`, linkage=`%s`\n",
			oracle.BindingModule, oracle.BindingVersion, oracle.BindingCommit,
			oracle.RuntimeRepo, oracle.RuntimeVersion, oracle.RuntimeCommit,
			oracle.OptimizationFlags, oracle.Linkage)
		fmt.Fprintf(&b, "- C oracle runtime flags=`%s`; grammar C/C++ flags=`%s` / `%s`; link flags=`%s`\n",
			oracle.RuntimeCFlags, oracle.GrammarCFlags, oracle.GrammarCXXFlags, oracle.LinkFlags)
		fmt.Fprintf(&b, "- C oracle driver sha256=`%s`; runtime tree=`%s`; admitted deep format=`%s`; timing=`%s`\n",
			oracle.DriverSHA256, oracle.RuntimeSourceTreeOID, oracle.DeepDigestFormat, oracle.TimingRegion)
		fmt.Fprintf(&b, "- C oracle compiler sha256=`%s`; measurement order=`%s`\n",
			oracle.CompilerSHA256, oracle.OrderProtocol)
	}
	if board.Config.ChildRSSMB > 0 {
		fmt.Fprintf(&b, "- child RSS limit: `%d MiB`\n", board.Config.ChildRSSMB)
	}
	if board.Config.CgoAdmissionRSSMB > 0 {
		fmt.Fprintf(&b, "- cgo admission RSS limit: `%d MiB`\n", board.Config.CgoAdmissionRSSMB)
	}
	if board.Config.Contended {
		fmt.Fprintf(&b, "\n**WARNING: contended run (%s) — smoke-only numbers, not authoritative.**\n", board.Config.ContendedNote)
	}
	for _, note := range board.Notes {
		fmt.Fprintf(&b, "\n> %s\n", note)
	}

	fmt.Fprintf(&b, "\n## Verdict summary\n\n")
	for _, bucket := range []string{perfScanBucketLePoint1, perfScanBucketLe12, perfScanBucketLe2, perfScanBucketGt2, perfScanBucketCliff, perfScanBucketNoData} {
		if n := board.Summary[bucket]; n > 0 {
			fmt.Fprintf(&b, "- `%s`: %d\n", bucket, n)
		}
	}

	if board.Gate != nil {
		fmt.Fprintf(&b, "\n## Hard zero-cliff gate\n\n")
		fmt.Fprintf(&b, "- outcome: `%s`\n", strings.ToUpper(board.Gate.Status))
		fmt.Fprintf(&b, "- full files evaluated: `%d/%d` (measured rows `%d`)\n",
			board.Gate.FullFilesEvaluated, board.Gate.FilesExpected, board.Gate.FilesMeasured)
		fmt.Fprintf(&b, "- failures: `%d`; full files at or below `%.2fx`: `%d`\n",
			len(board.Gate.Failures), board.Gate.FastFullParseRatio, len(board.Gate.FastFullFiles))
		fmt.Fprintf(&b, "\nThis is a timing/resource gate. Structural and error-tree parity remain owned by the separate correctness suites.\n")
		if len(board.Gate.Failures) > 0 {
			fmt.Fprintf(&b, "\n### Gate failures\n\n")
			for _, finding := range board.Gate.Failures {
				fmt.Fprintf(&b, "- **%s** `%s` axis=%s kind=%s status=%s ratio=%.4fx — %s\n",
					finding.Language, finding.Path, finding.Axis, finding.Kind, finding.Status, finding.Ratio, finding.Detail)
			}
		}
		if len(board.Gate.FastFullFiles) > 0 {
			fmt.Fprintf(&b, "\n### Full-parse files at least 10x faster than C\n\n")
			for _, finding := range board.Gate.FastFullFiles {
				fmt.Fprintf(&b, "- **%s** `%s` ratio=%.4fx — %s\n", finding.Language, finding.Path, finding.Ratio, finding.Detail)
			}
		}
	}

	if split := board.FullParseSplit; split != nil {
		fmt.Fprintf(&b, "\n## Fleet full-parse clean/error split\n\n")
		fmt.Fprintf(&b, "- classified files: `%d`; stopped subset: `%d`; error share: `%s`\n",
			split.ClassifiedFiles, split.StoppedFiles, perfScanFmtShare(split.ErrorShare))
		fmt.Fprintf(&b, "- clean: `%d/%d` timed, Go `%s`, C `%s`, ratio `%s`\n",
			split.Clean.FilesOK, split.Clean.Files, perfScanFmtNs(split.Clean.GoTotalNs),
			perfScanFmtNs(split.Clean.CTotalNs), perfScanFmtClassRatio(split.Clean))
		fmt.Fprintf(&b, "- error/non-clean: `%d/%d` timed, Go `%s`, C `%s`, ratio `%s`\n",
			split.Error.FilesOK, split.Error.Files, perfScanFmtNs(split.Error.GoTotalNs),
			perfScanFmtNs(split.Error.CTotalNs), perfScanFmtClassRatio(split.Error))
	}

	fmt.Fprintf(&b, "\n## Per-language scoreboard\n\n")
	fmt.Fprintf(&b, "| language | status | files | bytes | peak RSS | full Go | full C | full ratio | verdict |\n")
	fmt.Fprintf(&b, "|---|---|---|---|---|---|---|---|---|\n")
	for _, row := range board.Languages {
		full := row.Axes[perfScanAxisFull]
		var goNs, cNs int64
		if full != nil {
			goNs, cNs = full.GoTotalNs, full.CTotalNs
		}
		fmt.Fprintf(&b, "| %s | %s | %d/%d | %d | %s | %s | %s | %s | %s |\n",
			row.Language, row.Status, row.FilesMeasured, row.FilesSelected, row.BytesMeasured,
			perfScanFmtRSS(row.PeakRSSBytes), perfScanFmtNs(goNs), perfScanFmtNs(cNs),
			perfScanFmtRatio(full), row.Verdict)
	}

	perfScanRenderCleanErrorSplit(&b, board.Languages)

	var cliffLines []string
	for _, row := range board.Languages {
		for _, file := range row.Files {
			for _, axis := range []string{perfScanAxisFull, perfScanAxisNoEdit, perfScanAxisEdit} {
				fa, ok := file.Axes[axis]
				if !ok || fa == nil {
					continue
				}
				isCliff := fa.Verdict == perfScanBucketCliff || perfScanIsGoStop(fa.Stop)
				if !isCliff {
					continue
				}
				bound := ""
				if fa.RatioIsLowerBound {
					bound = ">="
				}
				cliffLines = append(cliffLines, fmt.Sprintf(
					"- **%s** `%s` axis=%s status=%s go=%s c=%s ratio%s%.1fx — %s",
					row.Language, file.Path, axis, fa.Status,
					perfScanFmtNs(fa.GoMedianNs), perfScanFmtNs(fa.CMedianNs),
					bound, fa.Ratio, fa.Detail))
			}
		}
	}
	if len(cliffLines) > 0 {
		fmt.Fprintf(&b, "\n## Cliff files (surfaced, not hung)\n\n")
		for _, line := range cliffLines {
			fmt.Fprintf(&b, "%s\n", line)
		}
	}

	perfScanRenderNonCleanClassifications(&b, board.Languages)

	var problems []string
	for _, row := range board.Languages {
		if row.Status != perfScanStatusOK {
			problems = append(problems, fmt.Sprintf("- **%s**: %s — %s", row.Language, row.Status, row.Detail))
		}
	}
	if len(problems) > 0 {
		fmt.Fprintf(&b, "\n## Languages not fully measured\n\n")
		for _, line := range problems {
			fmt.Fprintf(&b, "%s\n", line)
		}
	}
	fmt.Fprintf(&b, "\nBuckets: `%s` / `%s` / `%s` / `%s` / `%s` (ratio = Go median / C median; per-language ratio-by-total = sum of Go file medians / sum of C file medians; `>=` marks a lower bound from a budget timeout).\n",
		perfScanBucketLePoint1, perfScanBucketLe12, perfScanBucketLe2, perfScanBucketGt2, perfScanBucketCliff)
	return b.String()
}

// ---------------------------------------------------------------------------
// Pure-helper self-checks (no corpus, no C grammars, no subprocesses).
// ---------------------------------------------------------------------------

func TestPerfScanHelpersUnit(t *testing.T) {
	if got := perfScanVerdictBucket(0.10); got != perfScanBucketLePoint1 {
		t.Fatalf("bucket(0.10)=%s", got)
	}
	if got := perfScanVerdictBucket(1.0); got != perfScanBucketLe12 {
		t.Fatalf("bucket(1.0)=%s", got)
	}
	if got := perfScanVerdictBucket(1.9); got != perfScanBucketLe2 {
		t.Fatalf("bucket(1.9)=%s", got)
	}
	if got := perfScanVerdictBucket(9.9); got != perfScanBucketGt2 {
		t.Fatalf("bucket(9.9)=%s", got)
	}
	if got := perfScanVerdictBucket(17); got != perfScanBucketCliff {
		t.Fatalf("bucket(17)=%s", got)
	}
	if got := perfScanMedianNs([]int64{5, 1, 3}); got != 3 {
		t.Fatalf("median odd=%d", got)
	}
	if got := perfScanMedianNs([]int64{4, 2}); got != 3 {
		t.Fatalf("median even=%d", got)
	}
	out := &perfScanFileAxis{Status: "go_timeout"}
	perfScanFillAxis(out, nil, []int64{10_000_000}, false, true, 5*time.Second)
	if !out.RatioIsLowerBound || out.Verdict != perfScanBucketCliff {
		t.Fatalf("timeout lower-bound fill = %+v", out)
	}
	env := perfScanMergeEnv([]string{"A=1", "GTS_PERF_SCAN_LANG=old", "B=2"}, map[string]string{"GTS_PERF_SCAN_LANG": "go"})
	joined := strings.Join(env, " ")
	if strings.Contains(joined, "LANG=old") || !strings.Contains(joined, "GTS_PERF_SCAN_LANG=go") {
		t.Fatalf("mergeEnv=%v", env)
	}
	paths := perfScanPathList(" .\\compiler\\src\\dmd\\expressionsem.d, fsharp/examples/*.fs, groovy/subprojects/ ")
	if got, want := strings.Join(paths, ","), "compiler/src/dmd/expressionsem.d,fsharp/examples/*.fs,groovy/subprojects/"; got != want {
		t.Fatalf("path list = %q, want %q", got, want)
	}
	for _, tc := range []struct {
		name     string
		lang     string
		rel      string
		patterns []string
		want     bool
	}{
		{name: "exact relative", lang: "d", rel: "compiler/src/dmd/expressionsem.d", patterns: []string{"compiler/src/dmd/expressionsem.d"}, want: true},
		{name: "backslash relative", lang: "d", rel: "compiler/src/dmd/expressionsem.d", patterns: []string{`compiler\src\dmd\expressionsem.d`}, want: true},
		{name: "exact language relative", lang: "d", rel: "compiler/src/dmd/expressionsem.d", patterns: []string{"d/compiler/src/dmd/expressionsem.d"}, want: true},
		{name: "glob", lang: "fsharp", rel: "examples/ProvidedTypes.fs", patterns: []string{"fsharp/examples/*.fs"}, want: true},
		{name: "directory prefix", lang: "groovy", rel: "subprojects/performance/x.groovy", patterns: []string{"groovy/subprojects/"}, want: true},
		{name: "miss", lang: "go", rel: "src/main.go", patterns: []string{"d/compiler/src/dmd/expressionsem.d"}, want: false},
	} {
		if got := perfScanPathExcluded(tc.lang, tc.rel, tc.patterns); got != tc.want {
			t.Fatalf("%s: excluded=%v want %v", tc.name, got, tc.want)
		}
	}
	rss, ok := perfScanParseStatusRSSBytes("Name:\tperfscan\nVmRSS:\t  1537 kB\n")
	if !ok || rss != 1537*1024 {
		t.Fatalf("parse VmRSS = %d,%v; want %d,true", rss, ok, 1537*1024)
	}
	if _, ok := perfScanParseStatusRSSBytes("Name:\tperfscan\n"); ok {
		t.Fatal("parse VmRSS succeeded without VmRSS line")
	}
	t.Setenv(perfScanEnvChildRSSMB, "321")
	if got := perfScanLoadConfig().ChildRSSMB; got != 321 {
		t.Fatalf("ChildRSSMB = %d, want 321", got)
	}
	t.Setenv(perfScanEnvCgoRSSMB, "")
	if got := perfScanLoadConfig().CgoAdmissionRSSMB; got != perfScanDefaultCgoAdmissionRSSMB {
		t.Fatalf("CgoAdmissionRSSMB = %d, want default %d", got, perfScanDefaultCgoAdmissionRSSMB)
	}
	t.Setenv(perfScanEnvCgoRSSMB, "654")
	if got := perfScanLoadConfig().CgoAdmissionRSSMB; got != 654 {
		t.Fatalf("CgoAdmissionRSSMB = %d, want 654", got)
	}
	if got := perfScanGoParserStop(gotreesitter.ParseStopMemoryBudget, 5*time.Second); got.Class != perfScanStopParserBudget || got.Reason != string(gotreesitter.ParseStopMemoryBudget) {
		t.Fatalf("memory stop classification = %+v", got)
	}
	if got := perfScanGoParserStop(gotreesitter.ParseStopTimeout, 5*time.Second); got.Class != perfScanStopParserTimeout {
		t.Fatalf("timeout stop classification = %+v", got)
	}
	axisStop := &perfScanFileAxis{}
	perfScanRecordAttemptStop(axisStop, perfScanAttempt{stop: &perfScanStop{Class: perfScanStopParserBudget, Implementation: "go"}}, "rep", 1)
	perfScanRecordAttemptStop(axisStop, perfScanAttempt{stop: &perfScanStop{Class: perfScanStopCTimeout, Implementation: "c"}}, "rep", 2)
	if axisStop.Stop == nil || axisStop.Stop.Implementation != "go" || axisStop.Stop.Class != perfScanStopParserBudget {
		t.Fatalf("C stop overwrote causal Go stop: %+v", axisStop.Stop)
	}
	if got, err := perfScanExpectedCorpusLockDigest(); err != nil || got != "41c744279c8b1d7c9fe7b1b8e26fba733423e77cd48efea46927309c22d163ea" {
		t.Fatalf("checked corpus lock digest = %q,%v", got, err)
	}

	fragDir := t.TempDir()
	frag := &perfScanLanguage{
		Language: "perf_scan_synthetic",
		Status:   perfScanStatusRunning,
		Verdict:  perfScanBucketNoData,
	}
	perfScanSetActiveFile(frag, perfScanCorpusFile{rel: "src/synthetic.go", size: 0}, 2, 3)
	if err := perfScanWriteLangFragment(fragDir, frag); err != nil {
		t.Fatalf("write active fragment: %v", err)
	}
	fragData, err := os.ReadFile(filepath.Join(fragDir, "langs", "perf_scan_synthetic.json"))
	if err != nil {
		t.Fatalf("read active fragment: %v", err)
	}
	fragText := string(fragData)
	for _, want := range []string{
		`"active_file": "src/synthetic.go"`,
		`"active_file_index": 2`,
		`"active_file_bytes": 0`,
		`"detail": "measuring file 2/3: src/synthetic.go (0 bytes)"`,
	} {
		if !strings.Contains(fragText, want) {
			t.Fatalf("active fragment missing %s:\n%s", want, fragText)
		}
	}
	perfScanSetActiveAttempt(frag, perfScanAxisFull, "go", "rep", 1)
	if err := perfScanWriteLangFragment(fragDir, frag); err != nil {
		t.Fatalf("write active attempt fragment: %v", err)
	}
	fragData, err = os.ReadFile(filepath.Join(fragDir, "langs", "perf_scan_synthetic.json"))
	if err != nil {
		t.Fatalf("read active attempt fragment: %v", err)
	}
	fragText = string(fragData)
	for _, want := range []string{
		`"active_axis": "full"`,
		`"active_impl": "go"`,
		`"active_phase": "rep"`,
		`"active_attempt": 1`,
		`"detail": "measuring file 2/3: src/synthetic.go (0 bytes); full/go/rep attempt 1"`,
	} {
		if !strings.Contains(fragText, want) {
			t.Fatalf("active attempt fragment missing %s:\n%s", want, fragText)
		}
	}
	perfScanClearActiveFile(frag)
	if err := perfScanWriteLangFragment(fragDir, frag); err != nil {
		t.Fatalf("write cleared fragment: %v", err)
	}
	fragData, err = os.ReadFile(filepath.Join(fragDir, "langs", "perf_scan_synthetic.json"))
	if err != nil {
		t.Fatalf("read cleared fragment: %v", err)
	}
	fragText = string(fragData)
	if strings.Contains(fragText, "active_") || strings.Contains(fragText, `"detail":`) {
		t.Fatalf("cleared fragment retained active fields:\n%s", fragText)
	}

	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	fullSrc := []byte(`{"a":1}`)
	baseTree, err := parser.Parse(fullSrc)
	if err != nil {
		t.Fatal(err)
	}
	defer baseTree.Release()
	src := []byte(`{"a":1}   `)
	tree := gotreesitter.NewTree(baseTree.RootNode(), src, lang)
	_, att := (&perfScanLangMeasurer{budget: 5 * time.Second}).classifyGoAttempt(tree, nil, "", src, false, perfScanAttempt{})
	if att.status != "go_error" || !strings.Contains(att.detail, "truncated[SILENT]") {
		t.Fatalf("silent prefix tree classified as status=%q detail=%q, want go_error truncated[SILENT]", att.status, att.detail)
	}
}

func TestPerfScanHardGateUnit(t *testing.T) {
	fullAxis := func(ratio float64) *perfScanFileAxis {
		return &perfScanFileAxis{
			Status:     perfScanStatusOK,
			GoMedianNs: int64(ratio * 1000),
			CMedianNs:  1000,
			Ratio:      ratio,
		}
	}
	board := &perfScanScoreboard{
		Config: perfScanConfig{RequireFleet: true},
		Corpus: perfScanCorpusCoverage{LockLanguages: 1, SelectedLanguages: 1},
		Languages: []*perfScanLanguage{{
			Language:      "go",
			Status:        perfScanStatusOK,
			FilesSelected: 3,
			FilesMeasured: 3,
			Files: []*perfScanFile{
				{Path: "boundary.go", Axes: map[string]*perfScanFileAxis{perfScanAxisFull: fullAxis(10)}},
				{Path: "fast.go", Axes: map[string]*perfScanFileAxis{perfScanAxisFull: fullAxis(0.10)}},
				{Path: "cliff.go", Axes: map[string]*perfScanFileAxis{perfScanAxisFull: fullAxis(10.001)}},
			},
		}},
	}

	report := perfScanEvaluateHardGate(board)
	if report.Status != perfScanGateFail || len(report.Failures) != 1 || report.Failures[0].Kind != "ratio" {
		t.Fatalf("cliff gate report = %+v", report)
	}
	if report.FullFilesEvaluated != 3 || len(report.FastFullFiles) != 1 || report.FastFullFiles[0].Path != "fast.go" {
		t.Fatalf("full/fast file accounting = %+v", report)
	}

	board.Languages[0].Files[2].Axes[perfScanAxisFull] = fullAxis(10)
	report = perfScanEvaluateHardGate(board)
	if report.Status != perfScanGatePass || len(report.Failures) != 0 {
		t.Fatalf("exact 10x boundary must pass: %+v", report)
	}

	board.Languages[0].Files[0].Axes[perfScanAxisNoEdit] = &perfScanFileAxis{
		Status: "go_budget_stop",
		Stop: &perfScanStop{
			Class:          perfScanStopParserBudget,
			Reason:         string(gotreesitter.ParseStopMemoryBudget),
			Implementation: "go",
		},
	}
	report = perfScanEvaluateHardGate(board)
	if report.Status != perfScanGateFail || len(report.Failures) != 1 || report.Failures[0].Kind != "go_stop" {
		t.Fatalf("Go parser-budget stop must fail independently of full ratio: %+v", report)
	}
}

func TestPerfScanFullParseClassificationUnit(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	src := []byte(`{"a":1}`)
	cleanTree, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	clean := perfScanClassifyGoFull(cleanTree, perfScanAttempt{}, src)
	if clean.Class != perfScanClassClean || !clean.FullSpan || clean.RootHasError || clean.StoppedEarly || clean.GoStatus != perfScanStatusOK {
		t.Fatalf("clean classification = %+v", clean)
	}
	if clean.RecoveryNodeMemoPeakTier != "none" || clean.RecoveryNodeMemoPeakEntries != 0 || clean.RecoveryNodeMemoCollisions != 0 {
		t.Fatalf("clean memo classification = %+v", clean)
	}

	prefixNode := cleanTree.RootNode().Child(0).NamedChild(0)
	prefixTree := gotreesitter.NewTree(prefixNode, src, lang)
	prefix := perfScanClassifyGoFull(prefixTree, perfScanAttempt{}, src)
	prefixTree.Release()
	cleanTree.Release()
	if prefix.Class != perfScanClassError || prefix.FullSpan || !strings.Contains(prefix.Reason, "at or before first non-padding byte 0") || !strings.Contains(prefix.Reason, "end 7") {
		t.Fatalf("prefix-only classification = %+v", prefix)
	}

	errSrc := []byte(`{{{`)
	errorTree, err := parser.Parse(errSrc)
	if err != nil {
		t.Fatal(err)
	}
	errorClass := perfScanClassifyGoFull(errorTree, perfScanAttempt{}, errSrc)
	errorTree.Release()
	if errorClass.Class != perfScanClassError || !errorClass.FullSpan || !errorClass.RootHasError || !strings.Contains(errorClass.Reason, "ERROR") {
		t.Fatalf("error classification = %+v", errorClass)
	}

	stopped := perfScanClassifyGoFull(nil, perfScanAttempt{
		status: "go_budget_stop",
		detail: "parse stopped early (memory_budget)",
		stop: &perfScanStop{
			Class:  perfScanStopParserBudget,
			Reason: string(gotreesitter.ParseStopMemoryBudget),
			Detail: "parse stopped early (memory_budget)",
		},
	}, src)
	if stopped.Class != perfScanClassStopped || !stopped.StoppedEarly || stopped.StopReason != string(gotreesitter.ParseStopMemoryBudget) || stopped.GoStatus != "go_budget_stop" {
		t.Fatalf("stopped classification = %+v", stopped)
	}
}

// The full-span rule allows the root to start at or before the first
// non-padding byte (grammar-dependent leading padding may be part of the
// root), so a root starting after it is not full-span and the reason must
// state that at-or-before rule.
func TestPerfScanFullSpanReasonStatesLeadingPaddingRule(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	src := []byte(` {"a":1}`)
	cleanTree, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanTree.Release()
	prefixNode := cleanTree.RootNode().Child(0).NamedChild(0)
	prefixTree := gotreesitter.NewTree(prefixNode, src, lang)
	defer prefixTree.Release()
	prefix := perfScanClassifyGoFull(prefixTree, perfScanAttempt{}, src)
	if prefix.FullSpan {
		t.Fatalf("prefix-only classification is full span: %+v", prefix)
	}
	if !strings.Contains(prefix.Reason, "at or before first non-padding byte 1") || !strings.Contains(prefix.Reason, "end 8") {
		t.Fatalf("prefix-only classification = %+v, want reason stating start at or before first non-padding byte 1 and end 8", prefix)
	}
}

func TestPerfScanFullSpanReasonAllowsPaddingOnlyStart(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	src := []byte(`{"a":1}`)
	cleanTree, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanTree.Release()
	if root := cleanTree.RootNode(); root.StartByte() != 0 || root.EndByte() != 7 {
		t.Fatalf("clean root = [%d,%d), want [0,7)", root.StartByte(), root.EndByte())
	}
	// Root [0,7) against a 7-byte source whose first non-padding byte is
	// 1 (leading newline): start 0 is at or before 1 and end 7 equals
	// len(source), so the root is full-span clean. This is the
	// grammar-dependent padding case: the leading padding byte lies
	// inside the root span.
	fullSpan := perfScanClassifyGoFull(cleanTree, perfScanAttempt{}, []byte("\n{\"a\":1"))
	if !fullSpan.FullSpan || fullSpan.Class != perfScanClassClean {
		t.Fatalf("leading-newline classification = %+v, want full-span clean", fullSpan)
	}

	// Root [0,7) against the 9-byte padded source: not full-span (end
	// 7 != 9, although start 0 is at or before the first non-padding
	// byte 2). The reason must state the at-or-before rule and wanted
	// end separately rather than claiming a single want [2,9) span.
	classification := perfScanClassifyGoFull(cleanTree, perfScanAttempt{}, []byte("  {\"a\":1}"))
	if classification.FullSpan {
		t.Fatalf("padded-source classification is full span: %+v", classification)
	}
	if strings.Contains(classification.Reason, "want [2,9)") {
		t.Fatalf("classification reason = %q, must not contain %q", classification.Reason, "want [2,9)")
	}
	if !strings.Contains(classification.Reason, "at or before first non-padding byte 2") || !strings.Contains(classification.Reason, "end 9") {
		t.Fatalf("classification reason = %q, want start at or before first non-padding byte 2 and end 9", classification.Reason)
	}
}

func perfScanSyntheticCleanTree(src []byte) *gotreesitter.Tree {
	lang := grammars.JsonLanguage()
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		panic(err)
	}
	return tree
}

func perfScanSyntheticTimeoutAttempt() perfScanAttempt {
	return perfScanAttempt{
		ns:     500,
		status: "go_timeout",
		detail: "timed Go parse stopped",
		stop: &perfScanStop{
			Class:          perfScanStopParserTimeout,
			Reason:         string(gotreesitter.ParseStopTimeout),
			Implementation: "go",
			Detail:         "timed Go parse stopped",
		},
	}
}

func TestPerfScanWarmupClassificationSurvivesTimedFailureUnit(t *testing.T) {
	src := []byte("{}")
	goCalls := 0
	m := &perfScanLangMeasurer{
		cfg:    perfScanConfig{Warmup: 1, Reps: 1},
		budget: time.Second,
		goFullAttempt: func(_ []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
			goCalls++
			if goCalls == 1 {
				if !keepTree {
					t.Fatal("first warmup did not retain its classification tree")
				}
				return perfScanSyntheticCleanTree(src), perfScanAttempt{ns: 100}
			}
			return nil, perfScanSyntheticTimeoutAttempt()
		},
		cFullAttempt: func([]byte, *sitter.Tree, bool) (*sitter.Tree, perfScanAttempt) {
			return nil, perfScanAttempt{ns: 50}
		},
	}

	axis, classification := m.measureFull(src)
	if goCalls != 2 {
		t.Fatalf("Go full attempts=%d, want warmup+timed=2", goCalls)
	}
	if classification == nil || classification.Class != perfScanClassClean {
		t.Fatalf("timed failure overwrote first warmup classification: %+v", classification)
	}
	if axis.Status != "go_timeout" || axis.Stop == nil || axis.Stop.Phase != "rep" {
		t.Fatalf("timed failure was not retained on timing axis: %+v", axis)
	}
}

func TestPerfScanRejectedErrorRootRetainsClassificationFactsUnit(t *testing.T) {
	src := []byte("invalid")
	var retained *gotreesitter.Tree
	m := &perfScanLangMeasurer{
		cfg:    perfScanConfig{Warmup: 1, Reps: 1},
		budget: time.Second,
		cFullAttempt: func([]byte, *sitter.Tree, bool) (*sitter.Tree, perfScanAttempt) {
			return nil, perfScanAttempt{ns: 50}
		},
	}
	m.goFullAttempt = func(_ []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
		lang := grammars.JsonLanguage()
		parsed, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		errNode := parsed.RootNode().Child(0)
		tree := gotreesitter.NewTree(errNode, src, lang)
		retained = tree
		return m.classifyGoAttemptWithRetention(tree, nil, "", src, keepTree, keepTree, perfScanAttempt{ns: 100})
	}

	axis, classification := m.measureFull(src)
	if axis.Status != "go_error" {
		t.Fatalf("rejected ERROR-root axis = %+v, want go_error", axis)
	}
	if classification == nil || classification.Class != perfScanClassError || !classification.FullSpan || !classification.RootHasError {
		t.Fatalf("rejected ERROR-root classification = %+v", classification)
	}
	encoded, err := json.Marshal(classification)
	if err != nil {
		t.Fatalf("marshal classification: %v", err)
	}
	if !strings.Contains(string(encoded), `"full_span":true`) || !strings.Contains(string(encoded), `"root_has_error":true`) {
		t.Fatalf("serialized ERROR-root facts = %s", encoded)
	}
	if retained == nil || retained.RootNode() != nil {
		t.Fatalf("classification tree was not released after measurement")
	}
}

func TestPerfScanWarmupZeroTimedFailureStillRunsClassificationProbeUnit(t *testing.T) {
	src := []byte("{}")
	goCalls := 0
	var phases []string
	m := &perfScanLangMeasurer{
		cfg:    perfScanConfig{Warmup: 0, Reps: 1},
		budget: time.Second,
		progress: func(axis, impl, phase string, attempt int) {
			phases = append(phases, fmt.Sprintf("%s/%s/%s/%d", axis, impl, phase, attempt))
		},
		goFullAttempt: func(_ []byte, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
			goCalls++
			if goCalls == 1 {
				return nil, perfScanSyntheticTimeoutAttempt()
			}
			if !keepTree {
				t.Fatal("classification probe did not retain its tree")
			}
			return perfScanSyntheticCleanTree(src), perfScanAttempt{ns: 100}
		},
		cFullAttempt: func([]byte, *sitter.Tree, bool) (*sitter.Tree, perfScanAttempt) {
			return nil, perfScanAttempt{ns: 50}
		},
	}

	axis, classification := m.measureFull(src)
	if goCalls != 2 || len(phases) == 0 || phases[len(phases)-1] != "full/go/classify/1" {
		t.Fatalf("warmup=0 attempts=%d phases=%v, want timed failure then distinct probe", goCalls, phases)
	}
	if classification == nil || classification.Class != perfScanClassClean {
		t.Fatalf("post-failure classification probe = %+v", classification)
	}
	if axis.Status != "go_timeout" || axis.Stop == nil || axis.Stop.Phase != "rep" {
		t.Fatalf("classification probe changed timed failure: %+v", axis)
	}
}

func TestPerfScanClassificationProbeFailureDoesNotAffectGateUnit(t *testing.T) {
	src := []byte("{}")
	goCalls := 0
	m := &perfScanLangMeasurer{
		cfg:    perfScanConfig{Warmup: 0, Reps: 1},
		budget: time.Second,
		goFullAttempt: func([]byte, bool) (*gotreesitter.Tree, perfScanAttempt) {
			goCalls++
			if goCalls == 1 {
				return nil, perfScanAttempt{ns: 200}
			}
			return nil, perfScanAttempt{
				status: "go_budget_stop",
				detail: "classification probe stopped",
				stop: &perfScanStop{
					Class:          perfScanStopParserBudget,
					Reason:         string(gotreesitter.ParseStopMemoryBudget),
					Implementation: "go",
					Detail:         "classification probe stopped",
				},
			}
		},
		cFullAttempt: func([]byte, *sitter.Tree, bool) (*sitter.Tree, perfScanAttempt) {
			return nil, perfScanAttempt{ns: 100}
		},
	}

	axis, classification := m.measureFull(src)
	if classification == nil || classification.Class != perfScanClassStopped {
		t.Fatalf("classification-only failure = %+v", classification)
	}
	if axis.Status != perfScanStatusOK || axis.Stop != nil || axis.GoMedianNs != 200 || axis.CMedianNs != 100 || axis.Ratio != 2 {
		t.Fatalf("classification-only failure mutated timing axis: %+v", axis)
	}
	file := &perfScanFile{Path: "probe.json", Classification: classification, Axes: map[string]*perfScanFileAxis{perfScanAxisFull: axis}}
	board := &perfScanScoreboard{Languages: []*perfScanLanguage{{
		Language: "json", Status: perfScanStatusOK, FilesSelected: 1, FilesMeasured: 1, Files: []*perfScanFile{file},
	}}}
	report := perfScanEvaluateHardGate(board)
	if report.Status != perfScanGatePass || len(report.Failures) != 0 || report.FullFilesEvaluated != 1 {
		t.Fatalf("classification-only failure changed hard gate: %+v", report)
	}
}

func TestPerfScanCleanErrorSplitUnit(t *testing.T) {
	file := func(path, class string, goNs, cNs int64, status string) *perfScanFile {
		axis := &perfScanFileAxis{Status: status, GoMedianNs: goNs, CMedianNs: cNs}
		if goNs > 0 && cNs > 0 {
			axis.Ratio = float64(goNs) / float64(cNs)
		}
		return &perfScanFile{
			Path: path,
			Classification: &perfScanFileClassification{
				Class:    class,
				Reason:   class + " fixture",
				GoStatus: status,
			},
			Axes: map[string]*perfScanFileAxis{perfScanAxisFull: axis},
		}
	}

	t.Run("mixed", func(t *testing.T) {
		row := &perfScanLanguage{Language: "mixed", Files: []*perfScanFile{
			file("clean-a", perfScanClassClean, 200, 100, perfScanStatusOK),
			file("clean-b", perfScanClassClean, 400, 100, perfScanStatusOK),
			file("error-a", perfScanClassError, 900, 100, perfScanStatusOK),
			file("stopped-a", perfScanClassStopped, 0, 0, "go_budget_stop"),
		}}
		perfScanAggregateCleanErrorSplit(row)
		split := row.FullParseSplit
		if split == nil || split.ClassifiedFiles != 4 || split.Clean.Files != 2 || split.Clean.FilesOK != 2 || split.Error.Files != 2 || split.Error.FilesOK != 1 || split.StoppedFiles != 1 {
			t.Fatalf("mixed counts = %+v", split)
		}
		if split.Clean.GoTotalNs != 600 || split.Clean.CTotalNs != 200 || split.Clean.RatioByTotal != 3 || split.Error.GoTotalNs != 900 || split.Error.CTotalNs != 100 || split.Error.RatioByTotal != 9 || split.ErrorShare != 0.5 {
			t.Fatalf("mixed timings = %+v", split)
		}
	})

	t.Run("all-clean", func(t *testing.T) {
		row := &perfScanLanguage{Files: []*perfScanFile{
			file("clean-a", perfScanClassClean, 100, 100, perfScanStatusOK),
			file("clean-b", perfScanClassClean, 200, 100, perfScanStatusOK),
		}}
		perfScanAggregateCleanErrorSplit(row)
		if row.FullParseSplit == nil || row.FullParseSplit.Clean.Files != 2 || row.FullParseSplit.Error.Files != 0 || row.FullParseSplit.ErrorShare != 0 {
			t.Fatalf("all-clean split = %+v", row.FullParseSplit)
		}
	})

	t.Run("all-error", func(t *testing.T) {
		row := &perfScanLanguage{Files: []*perfScanFile{
			file("error-a", perfScanClassError, 300, 100, perfScanStatusOK),
			file("stopped-a", perfScanClassStopped, 0, 0, "go_timeout"),
		}}
		perfScanAggregateCleanErrorSplit(row)
		if row.FullParseSplit == nil || row.FullParseSplit.Clean.Files != 0 || row.FullParseSplit.Error.Files != 2 || row.FullParseSplit.StoppedFiles != 1 || row.FullParseSplit.ErrorShare != 1 {
			t.Fatalf("all-error split = %+v", row.FullParseSplit)
		}
	})
}

func TestPerfScanStaticAdmissionFailureRetainsGoEvidenceUnit(t *testing.T) {
	const lang = "go"
	entry, ok := parityEntriesByName[lang]
	if !ok {
		t.Fatal("Go registry entry is unavailable")
	}
	report, ok := paritySupportForName(lang)
	if !ok {
		t.Fatal("Go support report is unavailable")
	}
	goLang := entry.Language()
	if goLang == nil {
		t.Fatal("Go language is nil")
	}
	parser := gotreesitter.NewParser(goLang)
	const budget = time.Second
	parser.SetTimeoutMicros(uint64(budget.Microseconds()))
	m := &perfScanLangMeasurer{
		cfg: perfScanConfig{Warmup: 1, Reps: 2}, lang: lang,
		entry: entry, report: report, goLang: goLang, goPsr: parser,
		staticC: &staticCPerfOracle{}, budget: budget,
		staticAdmissionStatus: staticCStatusParserTimeout,
		staticAdmissionDetail: "bounded static C admission timeout",
	}
	axis, classification := m.measureFull([]byte("package p\n\nvar X = 1\n"))
	if axis.Status != staticCStatusParserTimeout || axis.GoMedianNs <= 0 || axis.CMedianNs != 0 || axis.Ratio != 0 || axis.Verdict != perfScanBucketNoData {
		t.Fatalf("C admission failure fabricated or dropped timing evidence: %+v", axis)
	}
	if classification == nil || classification.GoStatus != perfScanStatusOK || !classification.FullSpan || classification.StoppedEarly {
		t.Fatalf("bounded Go classification was not retained: %+v", classification)
	}
}

func TestPerfScanRejectsStaleSuccessfulFragment(t *testing.T) {
	cfg := perfScanConfig{
		CorpusRoot: "/corpus", Reps: 5, Warmup: 1,
		FileBudgetMS: 5_000, LangTimeoutMS: 600_000, MaxFiles: 16,
		MaxFileBytes: 4 << 20, Order: "largest", Axes: []string{perfScanAxisFull},
		ExecutionMode: perfScanExecutionSubprocess, StaticCTimingMode: staticCTimingModeParseWithOptions,
		HardGate: true,
	}
	const runID = "run-current"
	digest := perfScanConfigDigest(cfg)

	validFragment := func() *perfScanLanguage {
		return &perfScanLanguage{
			Language: "go", ChildRunID: runID, ConfigDigest: digest,
			Status: perfScanStatusOK, FilesSelected: 1, FilesMeasured: 1,
			Axes: map[string]*perfScanLangAxis{},
			Files: []*perfScanFile{{
				Path: "fixture.go", Bytes: 64,
				Classification: &perfScanFileClassification{Class: perfScanClassClean, Reason: "accepted", GoStatus: perfScanStatusOK, FullSpan: true},
				Axes: map[string]*perfScanFileAxis{perfScanAxisFull: {
					Status: perfScanStatusOK, GoMedianNs: 1000, GoMinNs: 900, GoMaxNs: 1100,
					CMedianNs: 1000, CMinNs: 900, CMaxNs: 1100, Ratio: 1, Verdict: perfScanBucketLe12,
				}},
			}},
		}
	}
	resolve := func(fragment *perfScanLanguage, fragErr, runErr error, stop *perfScanStop) *perfScanLanguage {
		return perfScanResolveChildFragment("go", cfg, runID, fragment, fragErr, runErr, stop, 0, 1, time.Minute, "")
	}
	gatePasses := func(row *perfScanLanguage) bool {
		board := &perfScanScoreboard{Config: cfg, Languages: []*perfScanLanguage{row}}
		return perfScanEvaluateHardGate(board).Status == perfScanGatePass
	}

	t.Run("previous_success_current_failure_before_writing", func(t *testing.T) {
		dir := t.TempDir()
		stale := validFragment()
		stale.ChildRunID = ""
		stale.ConfigDigest = ""
		if err := perfScanWriteLangFragment(dir, stale); err != nil {
			t.Fatal(err)
		}
		if _, err := perfScanReadLangFragmentForRun(dir, "go", runID); err == nil {
			t.Fatal("stale legacy fragment was readable as the current run fragment")
		}
		row := resolve(nil, os.ErrNotExist, errors.New("exit status 1"), nil)
		if row.Status == perfScanStatusOK || gatePasses(row) {
			t.Fatalf("stale successful fragment supplied current evidence: %+v", row)
		}
	})
	t.Run("current_success_then_process_failure", func(t *testing.T) {
		row := resolve(validFragment(), nil, errors.New("exit status 1"), nil)
		if row.Status == perfScanStatusOK || len(row.Files) != 1 || gatePasses(row) {
			t.Fatalf("successful fragment survived ordinary child exit 1: status=%q files=%d", row.Status, len(row.Files))
		}
	})
	t.Run("structured_stop_after_success_write", func(t *testing.T) {
		stop := &perfScanStop{Class: perfScanStopRSSLimit, Implementation: "c", Detail: "rss limit"}
		row := resolve(validFragment(), nil, errors.New("signal miss"), stop)
		if row.Status == perfScanStatusOK || gatePasses(row) {
			t.Fatalf("fragment with structured child stop was accepted: %q", row.Status)
		}
	})
	t.Run("another_run_identifier", func(t *testing.T) {
		fragment := validFragment()
		fragment.ChildRunID = "run-previous"
		row := resolve(fragment, nil, nil, nil)
		if row.Status == perfScanStatusOK || len(row.Files) != 0 || gatePasses(row) {
			t.Fatalf("fragment from another run was accepted: %+v", row)
		}
	})
	t.Run("another_language", func(t *testing.T) {
		fragment := validFragment()
		fragment.Language = "python"
		row := resolve(fragment, nil, nil, nil)
		if row.Status == perfScanStatusOK || gatePasses(row) {
			t.Fatalf("fragment for another language was accepted: %+v", row)
		}
	})
	t.Run("another_configuration", func(t *testing.T) {
		fragment := validFragment()
		fragment.ConfigDigest = strings.Repeat("0", 64)
		row := resolve(fragment, nil, nil, nil)
		if row.Status == perfScanStatusOK || gatePasses(row) {
			t.Fatalf("fragment for another configuration was accepted: %+v", row)
		}
	})
	t.Run("current_partial_timeout", func(t *testing.T) {
		fragment := validFragment()
		fragment.Status = perfScanStatusRunning
		stop := &perfScanStop{Class: perfScanStopWallTimeout, Detail: "killed after timeout"}
		row := resolve(fragment, nil, errors.New("signal killed"), stop)
		if row.Status != "lang_timeout" || gatePasses(row) {
			t.Fatalf("partial timeout fragment status=%q gatePass=%t, want lang_timeout failing gate", row.Status, gatePasses(row))
		}
	})
	t.Run("valid_current_success", func(t *testing.T) {
		row := resolve(validFragment(), nil, nil, nil)
		if row.Status != perfScanStatusOK || !gatePasses(row) {
			t.Fatalf("valid current success rejected: status=%q gatePass=%t row=%+v", row.Status, gatePasses(row), row)
		}
	})
}

type perfScanSelectionFakeInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i perfScanSelectionFakeInfo) Name() string       { return i.name }
func (i perfScanSelectionFakeInfo) Size() int64        { return i.size }
func (i perfScanSelectionFakeInfo) Mode() fs.FileMode  { return i.mode }
func (i perfScanSelectionFakeInfo) ModTime() time.Time { return time.Time{} }
func (i perfScanSelectionFakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i perfScanSelectionFakeInfo) Sys() any           { return nil }

type perfScanSelectionFakeEntry struct {
	name    string
	dir     bool
	size    int64
	mode    fs.FileMode
	infoErr error
}

func (e perfScanSelectionFakeEntry) Name() string { return e.name }
func (e perfScanSelectionFakeEntry) IsDir() bool  { return e.dir }
func (e perfScanSelectionFakeEntry) Type() fs.FileMode {
	if e.dir {
		return fs.ModeDir
	}
	return e.mode.Type()
}
func (e perfScanSelectionFakeEntry) Info() (fs.FileInfo, error) {
	if e.infoErr != nil {
		return nil, e.infoErr
	}
	mode := e.mode
	if e.dir {
		mode = fs.ModeDir | 0o755
	} else if mode == 0 {
		mode = 0o644
	}
	return perfScanSelectionFakeInfo{name: e.name, size: e.size, mode: mode}, nil
}

func TestPerfScanSelectionRejectsPartialWalk(t *testing.T) {
	langRoot := t.TempDir()
	cfg := perfScanConfig{CorpusRoot: langRoot, Order: "largest", MaxFiles: 2, Axes: []string{perfScanAxisFull}}
	dirEntry := func() perfScanSelectionFakeEntry {
		return perfScanSelectionFakeEntry{name: filepath.Base(langRoot), dir: true}
	}
	fileEntry := func(name string, size int64) perfScanSelectionFakeEntry {
		return perfScanSelectionFakeEntry{name: filepath.Base(name), size: size}
	}
	join := func(name string) string { return filepath.Join(langRoot, name) }

	t.Run("directory_enumeration_error", func(t *testing.T) {
		walk := func(root string, fn fs.WalkDirFunc) error {
			if err := fn(root, dirEntry(), nil); err != nil {
				return err
			}
			if err := fn(join("a.go"), fileEntry("a.go", 10), nil); err != nil {
				return err
			}
			return fn(join("blocked"), perfScanSelectionFakeEntry{name: "blocked", dir: true}, errors.New("permission denied"))
		}
		files, err := perfScanSelectFilesWithWalker(t, "go", cfg, langRoot, walk)
		if err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Fatalf("enumeration error err=%v files=%v, want descriptive failure", err, files)
		}
		if files != nil {
			t.Fatalf("partial walk yielded a successful file list: %v", files)
		}
	})
	t.Run("direntry_info_error", func(t *testing.T) {
		walk := func(root string, fn fs.WalkDirFunc) error {
			if err := fn(root, dirEntry(), nil); err != nil {
				return err
			}
			if err := fn(join("a.go"), fileEntry("a.go", 10), nil); err != nil {
				return err
			}
			bad := fileEntry("b.go", 20)
			bad.infoErr = errors.New("stale dir entry")
			return fn(join("b.go"), bad, nil)
		}
		files, err := perfScanSelectFilesWithWalker(t, "go", cfg, langRoot, walk)
		if err == nil || !strings.Contains(err.Error(), "b.go") {
			t.Fatalf("info error err=%v files=%v, want descriptive failure", err, files)
		}
		if files != nil {
			t.Fatalf("partial walk yielded a successful file list: %v", files)
		}
	})
	t.Run("relative_path_error", func(t *testing.T) {
		walk := func(root string, fn fs.WalkDirFunc) error {
			if err := fn(root, dirEntry(), nil); err != nil {
				return err
			}
			return fn("relative.go", fileEntry("relative.go", 10), nil)
		}
		files, err := perfScanSelectFilesWithWalker(t, "go", cfg, langRoot, walk)
		if err == nil || !strings.Contains(err.Error(), "relative.go") {
			t.Fatalf("relative path error err=%v files=%v, want descriptive failure", err, files)
		}
		if files != nil {
			t.Fatalf("partial walk yielded a successful file list: %v", files)
		}
	})
	t.Run("readable_tree_control", func(t *testing.T) {
		walk := func(root string, fn fs.WalkDirFunc) error {
			entries := []perfScanSelectionFakeEntry{
				dirEntry(),
				fileEntry("b.go", 10),
				fileEntry("a.go", 10),
				fileEntry("c.go", 20),
				{name: "link.go", size: 999, mode: fs.ModeSymlink | 0o777},
			}
			for _, entry := range entries {
				path := root
				if entry.name != filepath.Base(root) {
					path = join(entry.name)
				}
				if err := fn(path, entry, nil); err != nil {
					return err
				}
			}
			return nil
		}
		files, err := perfScanSelectFilesWithWalker(t, "go", cfg, langRoot, walk)
		if err != nil {
			t.Fatalf("readable tree control: %v", err)
		}
		if len(files) != 2 || files[0].rel != "a.go" || files[1].rel != "c.go" {
			t.Fatalf("largest selection with tie ordering = %+v, want [a.go c.go]", files)
		}
	})
}

func TestPerfScanIncrementalHandleReplacement(t *testing.T) {
	t.Run("counting_same_pointer_and_distinct", func(t *testing.T) {
		releases := map[*int]int{}
		release := func(handle *int) { releases[handle]++ }
		same := new(int)
		distinct := new(int)
		current := same
		for i := 0; i < 5; i++ {
			current = perfScanReplaceOwnedHandle(current, same, release)
		}
		if releases[same] != 5 {
			t.Fatalf("five same-pointer acquisitions released %d superseded handles, want 5", releases[same])
		}
		current = perfScanReplaceOwnedHandle(current, distinct, release)
		if releases[same] != 6 {
			t.Fatalf("distinct replacement released same handle %d times total, want 6", releases[same])
		}
		// A failed acquisition never reaches replacement (see
		// TestPerfScanMeasureNoEditFailedIncrementalKeepsBaseTree): the
		// caller keeps the current handle and releases it once at the end.
		release(current)
		if releases[distinct] != 1 || releases[nil] != 0 {
			t.Fatalf("final releases distinct=%d nil=%d, want 1 and 0", releases[distinct], releases[nil])
		}
	})

	t.Run("real_unchanged_reparse", func(t *testing.T) {
		parser := gotreesitter.NewParser(grammars.JsonLanguage())
		src := []byte(`{"answer":42}`)
		current, err := parser.Parse(src)
		if err != nil || current == nil {
			t.Fatalf("parse: %v", err)
		}
		for i := 0; i < 5; i++ {
			next, err := parser.ParseIncremental(src, current)
			if err != nil || next == nil {
				t.Fatalf("unchanged reparse %d: %v", i+1, err)
			}
			if next != current {
				t.Fatalf("unchanged reparse %d returned a distinct tree; the same-pointer case is no longer exercised", i+1)
			}
			current = perfScanReplaceOwnedHandle(current, next, releaseGoTree)
			if current.RootNode() == nil || current.RootNode().EndByte() != uint32(len(src)) {
				t.Fatalf("tree unusable after same-pointer replacement %d", i+1)
			}
		}
		releaseGoTree(current)
		if current.RootNode() != nil {
			t.Fatalf("tree still live after final release: extra handles leaked by same-pointer replacements")
		}
	})
}

// perfScanJSONHandleMeasurer builds a measurer with real Go and C JSON
// parsers for the owned-handle tests below. measureNoEdit/measureEdit call
// cAttempt directly (no C hook), so the C side needs a real parser.
func perfScanJSONHandleMeasurer(t *testing.T, reps int) *perfScanLangMeasurer {
	t.Helper()
	budget := 5 * time.Second
	goLang := grammars.JsonLanguage()
	goPsr := gotreesitter.NewParser(goLang)
	goPsr.SetTimeoutMicros(uint64(budget.Microseconds()))
	cLang, err := ParityCLanguage("json")
	if err != nil {
		t.Fatalf("load C JSON parser: %v", err)
	}
	cPsr := sitter.NewParser()
	t.Cleanup(func() { cPsr.Close() })
	if err := cPsr.SetLanguage(cLang); err != nil {
		t.Fatalf("C SetLanguage: %v", err)
	}
	cPsr.SetTimeoutMicros(uint64(budget.Microseconds()))
	return &perfScanLangMeasurer{
		cfg:     perfScanConfig{Warmup: 1, Reps: reps},
		lang:    "json",
		goLang:  goLang,
		cLang:   cLang,
		goPsr:   goPsr,
		cPsr:    cPsr,
		budget:  budget,
		editMax: 16,
	}
}

// An unchanged no-edit reparse returns the same tree pointer with one extra
// owned handle per rep. measureNoEdit must release the superseded handle on
// every rep (perfScanReplaceOwnedHandle), not only when the pointer changes,
// or the final release leaves extraHandles > 0 and the tree stays live.
func TestPerfScanMeasureNoEditReleasesRetainedTree(t *testing.T) {
	src := []byte(`{"a":1}`)
	m := perfScanJSONHandleMeasurer(t, 5)
	var base *gotreesitter.Tree
	calls := 0
	distinct := false
	m.goIncrementalAttempt = func(incrSrc []byte, old *gotreesitter.Tree, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
		calls++
		if base == nil {
			base = old
		}
		start := time.Now()
		tree, err := m.goPsr.ParseIncremental(incrSrc, old)
		att := perfScanAttempt{ns: time.Since(start).Nanoseconds()}
		if tree != nil && tree != old {
			distinct = true
		}
		return m.classifyGoAttempt(tree, err, "", incrSrc, keepTree, att)
	}

	axis := m.measureNoEdit(src)
	if axis.Status != perfScanStatusOK {
		t.Fatalf("measureNoEdit status=%q detail=%q, want ok", axis.Status, axis.Detail)
	}
	if calls != 5 {
		t.Fatalf("incremental attempts=%d, want Reps=5", calls)
	}
	if distinct {
		t.Fatalf("unchanged reparse returned a distinct tree; the same-pointer case is no longer exercised")
	}
	if base == nil {
		t.Fatal("incremental hook never saw the base tree")
	}
	if base.RootNode() != nil {
		t.Fatalf("retained base tree still live after measureNoEdit: extra handles leaked")
	}
}

// A failed incremental acquisition never reaches replacement: measureNoEdit
// keeps the current handle and releases it exactly once at the end (the
// counting releaseGo hook observes the releases; it never calls the real
// Release, so the test frees the one real base handle itself afterwards).
func TestPerfScanMeasureNoEditFailedIncrementalKeepsBaseTree(t *testing.T) {
	src := []byte(`{"a":1}`)
	m := perfScanJSONHandleMeasurer(t, 5)
	var base *gotreesitter.Tree
	calls := 0
	releases := map[*gotreesitter.Tree]int{}
	m.releaseGo = func(tree *gotreesitter.Tree) { releases[tree]++ }
	m.goIncrementalAttempt = func(_ []byte, old *gotreesitter.Tree, _ bool) (*gotreesitter.Tree, perfScanAttempt) {
		calls++
		if base == nil {
			base = old
		}
		return nil, perfScanAttempt{ns: 100, status: "go_error", detail: "injected incremental failure"}
	}

	axis := m.measureNoEdit(src)
	if axis.Status != "go_error" {
		t.Fatalf("measureNoEdit status=%q detail=%q, want injected go_error", axis.Status, axis.Detail)
	}
	if calls != 1 {
		t.Fatalf("incremental attempts=%d, want 1 (loop breaks on failure)", calls)
	}
	if base == nil {
		t.Fatal("incremental hook never saw the base tree")
	}
	if releases[base] != 1 || releases[nil] != 0 {
		t.Fatalf("releases base=%d nil=%d, want exactly the final release of the kept handle", releases[base], releases[nil])
	}
	releaseGoTree(base)
	if base.RootNode() != nil {
		t.Fatalf("cleanup release did not free the base tree")
	}
}

// With the real engine an edited reparse always returns a new tree
// (Tree.Edit invalidates unchanged-tree reuse), so measureEdit's
// unconditional release is defensive today and no real-engine test can
// fail on a conditional-release revert there. This fake covers it: the
// incremental hook returns the old pointer as a retained acquisition, the
// counting releaseGo hook records releases without calling the real
// Release, and releases must equal acquisitions (1 base + Reps). A
// conditional release would count only the final release.
func TestPerfScanMeasureEditReleasesSamePointerFake(t *testing.T) {
	src := []byte(`{"a":1}`)
	const reps = 5
	m := perfScanJSONHandleMeasurer(t, reps)
	var base *gotreesitter.Tree
	inLoop := false
	probeCalls := 0
	fakeAcquisitions := 0
	releases := map[*gotreesitter.Tree]int{}
	m.releaseGo = func(tree *gotreesitter.Tree) { releases[tree]++ }
	m.progress = func(axis, impl, phase string, _ int) {
		if axis == perfScanAxisEdit && impl == "go" && phase == "rep" {
			inLoop = true
		}
	}
	m.goIncrementalAttempt = func(incrSrc []byte, old *gotreesitter.Tree, keepTree bool) (*gotreesitter.Tree, perfScanAttempt) {
		if !inLoop {
			// findEditCase probe: real parse so candidate selection
			// stays real on both parsers.
			probeCalls++
			start := time.Now()
			tree, err := m.goPsr.ParseIncremental(incrSrc, old)
			att := perfScanAttempt{ns: time.Since(start).Nanoseconds()}
			return m.classifyGoAttempt(tree, err, "", incrSrc, keepTree, att)
		}
		if base == nil {
			base = old
		}
		fakeAcquisitions++
		return old, perfScanAttempt{ns: 100}
	}

	axis := m.measureEdit(src)
	if axis.Status != perfScanStatusOK {
		t.Fatalf("measureEdit status=%q detail=%q, want ok", axis.Status, axis.Detail)
	}
	if probeCalls == 0 {
		t.Fatal("findEditCase never probed the incremental hook")
	}
	if fakeAcquisitions != reps {
		t.Fatalf("fake acquisitions=%d, want Reps=%d", fakeAcquisitions, reps)
	}
	if base == nil {
		t.Fatal("incremental hook never saw the measure base tree")
	}
	if want := reps + 1; releases[base] != want || releases[nil] != 0 {
		t.Fatalf("releases base=%d nil=%d, want %d (1 base + %d reps) and 0", releases[base], releases[nil], want, reps)
	}
	// The counting hook never called the real Release; free the one real
	// handle held by the base parse.
	releaseGoTree(base)
	if base.RootNode() != nil {
		t.Fatalf("cleanup release did not free the base tree")
	}
}

func TestPerfScanStaticTimeoutPreservesGoStop(t *testing.T) {
	writeStaticScript := func(t *testing.T, body string) *staticCPerfOracle {
		t.Helper()
		artifact := filepath.Join(t.TempDir(), "fake-static-oracle")
		if err := os.WriteFile(artifact, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return &staticCPerfOracle{artifact: artifact}
	}
	timeoutScript := "printf 'schema=" + staticCPerfSchema + "\\naxis=full\\nstatus=c_timeout\\n'"
	okScript := "printf 'schema=" + staticCPerfSchema + "\\naxis=full\\nsample_ns=100\\nstatus=ok\\n'"

	newMeasurer := func(t *testing.T, staticFirst bool, script string, goFails bool) *perfScanLangMeasurer {
		t.Helper()
		return &perfScanLangMeasurer{
			cfg:          perfScanConfig{Warmup: 1, Reps: 1, Axes: []string{perfScanAxisFull}},
			budget:       time.Second,
			staticC:      writeStaticScript(t, script),
			staticCFirst: staticFirst,
			goFullAttempt: func(_ []byte, _ bool) (*gotreesitter.Tree, perfScanAttempt) {
				if goFails {
					return nil, perfScanSyntheticTimeoutAttempt()
				}
				return nil, perfScanAttempt{ns: 100}
			},
		}
	}
	assertGoStopRetained := func(t *testing.T, axis *perfScanFileAxis, wantGoTimeouts int) {
		t.Helper()
		if axis.Stop == nil || axis.Stop.Implementation != "go" || axis.Stop.Class != perfScanStopParserTimeout || axis.Stop.Phase != "warmup" {
			t.Fatalf("first causal Go stop was not retained: %+v", axis.Stop)
		}
		if !strings.Contains(axis.Detail, "c_timeout") {
			t.Fatalf("secondary C timeout detail was lost: %q", axis.Detail)
		}
		row := &perfScanLanguage{
			Language: "synthetic", Status: perfScanStatusOK,
			FilesSelected: 1, FilesMeasured: 1,
			Axes:  map[string]*perfScanLangAxis{},
			Files: []*perfScanFile{{Path: "fixture", Axes: map[string]*perfScanFileAxis{perfScanAxisFull: axis}}},
		}
		perfScanAggregateLanguage(row, perfScanConfig{Axes: []string{perfScanAxisFull}})
		agg := row.Axes[perfScanAxisFull]
		if agg == nil || agg.GoStops != 1 || agg.GoTimeouts != wantGoTimeouts {
			t.Fatalf("aggregate Go stop counts = %+v, want one Go stop and %d Go timeout status rows", agg, wantGoTimeouts)
		}
		board := &perfScanScoreboard{Languages: []*perfScanLanguage{row}}
		report := perfScanEvaluateHardGate(board)
		found := false
		for _, finding := range report.Failures {
			if finding.Kind == "go_stop" && finding.Stop != nil && finding.Stop.Implementation == "go" {
				found = true
			}
		}
		if !found {
			t.Fatalf("hard gate has no go_stop finding for retained Go stop: %+v", report.Failures)
		}
	}

	t.Run("go_first", func(t *testing.T) {
		axis, _ := newMeasurer(t, false, timeoutScript, true).measureFull([]byte("{}"))
		assertGoStopRetained(t, axis, 1)
	})
	t.Run("c_first", func(t *testing.T) {
		axis, _ := newMeasurer(t, true, timeoutScript, true).measureFull([]byte("{}"))
		// C-first keeps the existing first-status string (the C measurement
		// status) while the retained stop attribution is the Go stop.
		assertGoStopRetained(t, axis, 0)
	})
	t.Run("c_only_timeout", func(t *testing.T) {
		axis, _ := newMeasurer(t, false, timeoutScript, false).measureFull([]byte("{}"))
		if axis.Stop == nil || axis.Stop.Implementation != "c" || axis.Stop.Class != perfScanStopCTimeout || axis.Stop.Phase != "static_sidecar" {
			t.Fatalf("C-only timeout stop = %+v, want static_sidecar C timeout", axis.Stop)
		}
	})
	t.Run("successful_measurements", func(t *testing.T) {
		axis, _ := newMeasurer(t, false, okScript, false).measureFull([]byte("{}"))
		if axis.Status != perfScanStatusOK || axis.Stop != nil || axis.GoMedianNs != 100 || axis.CMedianNs != 100 {
			t.Fatalf("successful mixed measurement axis = %+v", axis)
		}
	})
}

func TestPerfScanCgoResourceAdmissionRetainsGoEvidenceUnit(t *testing.T) {
	const lang = "go"
	entry, ok := parityEntriesByName[lang]
	if !ok {
		t.Fatal("Go registry entry is unavailable")
	}
	report, ok := paritySupportForName(lang)
	if !ok {
		t.Fatal("Go support report is unavailable")
	}
	goLang := entry.Language()
	if goLang == nil {
		t.Fatal("Go language is nil")
	}
	parser := gotreesitter.NewParser(goLang)
	const budget = time.Second
	parser.SetTimeoutMicros(uint64(budget.Microseconds()))
	resourceStop := &perfScanStop{
		Class:          perfScanStopRSSLimit,
		Implementation: "c",
		Phase:          "oracle_admission",
		Attempt:        1,
		Detail:         "cgo admission exceeded 16 MiB",
	}
	m := &perfScanLangMeasurer{
		cfg: perfScanConfig{Warmup: 1, Reps: 2}, lang: lang,
		entry: entry, report: report, goLang: goLang, goPsr: parser,
		staticC:               &staticCPerfOracle{},
		budget:                budget,
		staticAdmissionStatus: staticCStatusResourceLimit,
		staticAdmissionDetail: resourceStop.Detail,
		staticAdmissionStop:   resourceStop,
	}
	axis, classification := m.measureFull([]byte("package p\n\nvar X = 1\n"))
	if axis.Status != staticCStatusResourceLimit || axis.GoMedianNs <= 0 || axis.CMedianNs != 0 || axis.Ratio != 0 || axis.Verdict != perfScanBucketNoData {
		t.Fatalf("C resource admission fabricated or dropped timing evidence: %+v", axis)
	}
	if axis.Stop == nil || axis.Stop.Class != perfScanStopRSSLimit || axis.Stop.Implementation != "c" || axis.Stop.Phase != "oracle_admission" {
		t.Fatalf("C resource admission lost stop evidence: %+v", axis.Stop)
	}
	if classification == nil || classification.GoStatus != perfScanStatusOK || !classification.FullSpan || classification.StoppedEarly {
		t.Fatalf("bounded Go classification was not retained: %+v", classification)
	}
}

func TestPerfScanCleanErrorSerializationAndMarkdownUnit(t *testing.T) {
	row := &perfScanLanguage{
		Language:      "synthetic",
		Status:        perfScanStatusOK,
		FilesSelected: 2,
		FilesMeasured: 2,
		Axes:          map[string]*perfScanLangAxis{},
		Files: []*perfScanFile{
			{
				Path: "clean.go",
				Classification: &perfScanFileClassification{
					Class: perfScanClassClean, Reason: "accepted full-span Go tree without ERROR nodes", GoStatus: perfScanStatusOK, FullSpan: true,
				},
				Axes: map[string]*perfScanFileAxis{perfScanAxisFull: {Status: perfScanStatusOK, GoMedianNs: 200, CMedianNs: 100, Ratio: 2}},
			},
			{
				Path: "broken.go",
				Classification: &perfScanFileClassification{
					Class: perfScanClassError, Reason: "Go root contains ERROR nodes", GoStatus: perfScanStatusOK, FullSpan: true, RootHasError: true,
				},
				Axes: map[string]*perfScanFileAxis{perfScanAxisFull: {Status: perfScanStatusOK, GoMedianNs: 600, CMedianNs: 100, Ratio: 6}},
			},
		},
	}
	perfScanAggregateCleanErrorSplit(row)
	board := &perfScanScoreboard{
		Schema:    perfScanSchema,
		Config:    perfScanConfig{Axes: []string{perfScanAxisFull}},
		Summary:   map[string]int{},
		Languages: []*perfScanLanguage{row},
	}

	data, err := json.Marshal(board)
	if err != nil {
		t.Fatalf("marshal scoreboard: %v", err)
	}
	text := string(data)
	for _, want := range []string{`"classification"`, `"class":"error"`, `"full_parse_split"`, `"error_share":0.5`, `"ratio_by_total":6`} {
		if !strings.Contains(text, want) {
			t.Fatalf("scoreboard JSON missing %s: %s", want, text)
		}
	}

	var old perfScanFile
	if err := json.Unmarshal([]byte(`{"path":"old.go","bytes":1,"axes":{}}`), &old); err != nil {
		t.Fatalf("unmarshal legacy file row: %v", err)
	}
	if old.Classification != nil {
		t.Fatalf("legacy row unexpectedly classified: %+v", old.Classification)
	}

	markdown := perfScanRenderMarkdown(board)
	for _, want := range []string{
		"## Full-parse clean/error split",
		"| synthetic | 1/1 |",
		"6.00x | 50.0% |",
		"## Non-clean full-parse classifications",
		"`broken.go` class=error status=ok — Go root contains ERROR nodes",
	} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("scoreboard markdown missing %q:\n%s", want, markdown)
		}
	}
}

func TestPerfScanWarmupZeroClassifiesAfterTimedSamplesUnit(t *testing.T) {
	const lang = "json"
	entry, ok := parityEntriesByName[lang]
	if !ok {
		t.Fatal("json registry entry is unavailable")
	}
	report, ok := paritySupportForName(lang)
	if !ok {
		t.Fatal("json support report is unavailable")
	}
	goLang := entry.Language()
	if goLang == nil {
		t.Fatal("json Go language is nil")
	}
	cLang, err := ParityCLanguage(lang)
	if err != nil {
		t.Fatalf("load JSON C language: %v", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("set JSON C language: %v", err)
	}

	const reps = 2
	var phases []string
	m := &perfScanLangMeasurer{
		cfg:    perfScanConfig{Reps: reps, Warmup: 0},
		lang:   lang,
		entry:  entry,
		report: report,
		goLang: goLang,
		cLang:  cLang,
		goPsr:  gotreesitter.NewParser(goLang),
		cPsr:   cParser,
		budget: 5 * time.Second,
		progress: func(axis, impl, phase string, attempt int) {
			phases = append(phases, fmt.Sprintf("%s/%s/%s/%d", axis, impl, phase, attempt))
		},
	}
	m.goPsr.SetTimeoutMicros(uint64(m.budget.Microseconds()))
	m.cPsr.SetTimeoutMicros(uint64(m.budget.Microseconds()))

	axis, classification := m.measureFull([]byte(`{"answer":42}`))
	if axis.Status != perfScanStatusOK || axis.GoMedianNs <= 0 || axis.CMedianNs <= 0 || axis.Ratio <= 0 {
		t.Fatalf("warmup=0 full axis lost successful timing totals: %+v", axis)
	}
	if classification == nil || classification.Class != perfScanClassClean {
		t.Fatalf("warmup=0 classification = %+v", classification)
	}
	want := []string{
		"full/go/rep/1",
		"full/c/rep/1",
		"full/go/rep/2",
		"full/c/rep/2",
		"full/go/classify/1",
	}
	if strings.Join(phases, ",") != strings.Join(want, ",") {
		t.Fatalf("warmup=0 phase order = %v, want %v", phases, want)
	}
}
