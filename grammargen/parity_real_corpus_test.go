package grammargen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
)

const (
	realCorpusEnableEnv          = "GTS_GRAMMARGEN_REAL_CORPUS_ENABLE"
	realCorpusRootEnv            = "GTS_GRAMMARGEN_REAL_CORPUS_ROOT"
	realCorpusProfileEnv         = "GTS_GRAMMARGEN_REAL_CORPUS_PROFILE"
	realCorpusMaxCasesEnv        = "GTS_GRAMMARGEN_REAL_CORPUS_MAX_CASES"
	realCorpusMaxSampleBytesEnv  = "GTS_GRAMMARGEN_REAL_CORPUS_MAX_SAMPLE_BYTES"
	realCorpusCandidateMultEnv   = "GTS_GRAMMARGEN_REAL_CORPUS_CANDIDATE_MULTIPLIER"
	realCorpusMaxSecsPerGramEnv  = "GTS_GRAMMARGEN_REAL_CORPUS_MAX_SECONDS_PER_GRAMMAR"
	realCorpusMaxGrammarsEnv     = "GTS_GRAMMARGEN_REAL_CORPUS_MAX_GRAMMARS"
	realCorpusRequireParityEnv   = "GTS_GRAMMARGEN_REAL_CORPUS_REQUIRE_PARITY"
	realCorpusRatchetUpdateEnv   = "GTS_GRAMMARGEN_REAL_CORPUS_RATCHET_UPDATE"
	realCorpusRatchetRebaseEnv   = "GTS_GRAMMARGEN_REAL_CORPUS_RATCHET_REBASE"
	realCorpusFloorsPathEnv      = "GTS_GRAMMARGEN_REAL_CORPUS_FLOORS_PATH"
	realCorpusAllowPartialEnv    = "GTS_GRAMMARGEN_REAL_CORPUS_ALLOW_PARTIAL"
	realCorpusSkipEnv            = "GTS_GRAMMARGEN_REAL_CORPUS_SKIP"
	realCorpusOnlyEnv            = "GTS_GRAMMARGEN_REAL_CORPUS_ONLY"
	realCorpusDiagEnv            = "GTS_GRAMMARGEN_REAL_CORPUS_DIAG"
	realCorpusParseTimeoutEnv    = "GTS_GRAMMARGEN_REAL_CORPUS_PARSE_TIMEOUT"
	realCorpusGenerateTimeoutEnv = "GTS_GRAMMARGEN_REAL_CORPUS_GENERATE_TIMEOUT"
	realCorpusFloorsFileVersion  = 3
	maxRealCorpusWalkFiles       = 6000
)

type realCorpusMetrics struct {
	Eligible    int `json:"eligible"`
	NoError     int `json:"no_error"`
	SExprParity int `json:"sexpr_parity"`
	DeepParity  int `json:"deep_parity"`
}

type realCorpusFloorFile struct {
	Version       int                          `json:"version"`
	GeneratedAt   string                       `json:"generated_at"`
	CommitSHA     string                       `json:"commit_sha,omitempty"`
	CorpusRoot    string                       `json:"corpus_root"`
	Profile       string                       `json:"profile"`
	MaxCases      int                          `json:"max_cases"`
	MaxSampleB    int                          `json:"max_sample_bytes"`
	GrammarCount  int                          `json:"grammar_count"`
	TotalEligible int                          `json:"total_eligible"`
	TotalNoError  int                          `json:"total_no_error"`
	TotalSExpr    int                          `json:"total_sexpr_parity"`
	TotalDeep     int                          `json:"total_deep_parity"`
	Metrics       map[string]realCorpusMetrics `json:"metrics"`
}

type realCorpusProfile string

const (
	realCorpusProfileSmoke      realCorpusProfile = "smoke"
	realCorpusProfileBalanced   realCorpusProfile = "balanced"
	realCorpusProfileAggressive realCorpusProfile = "aggressive"
)

type realCorpusSampleSource string

const (
	realCorpusSourceCorpusBlock realCorpusSampleSource = "corpus_block"
	realCorpusSourceCorpusRaw   realCorpusSampleSource = "corpus_raw"
	realCorpusSourceRepoRaw     realCorpusSampleSource = "repo_raw"
)

type realCorpusSampleCandidate struct {
	Text   string
	Trim   string
	Size   int
	Source realCorpusSampleSource
	Path   string
}

type realCorpusCollectConfig struct {
	TargetEligible      int
	MaxSampleBytes      int
	CandidateMultiplier int
	Profile             realCorpusProfile
}

func TestMultiGrammarImportRealCorpusParity(t *testing.T) {
	if !getenvBool(realCorpusEnableEnv) {
		t.Skipf("set %s=1 to enable real-corpus grammargen parity checks", realCorpusEnableEnv)
	}

	root := strings.TrimSpace(os.Getenv(realCorpusRootEnv))
	if root == "" {
		root = "/tmp/grammar_parity"
	}
	// Enabled runs must positively execute (A8-10): no skip on a bad root.
	if err := validateRealCorpusRoot(root); err != nil {
		t.Fatalf("%v", err)
	}

	profile := parseRealCorpusProfile(os.Getenv(realCorpusProfileEnv))
	strictInt := func(key string, def int, allowZero bool) int {
		n, err := getenvIntStrict(key, def, allowZero)
		if err != nil {
			t.Fatalf("%v", err)
		}
		return n
	}
	maxCases := strictInt(realCorpusMaxCasesEnv, defaultMaxCasesForProfile(profile), false)
	maxSampleBytes := strictInt(realCorpusMaxSampleBytesEnv, defaultMaxSampleBytesForProfile(profile), false)
	candidateMult := strictInt(realCorpusCandidateMultEnv, defaultCandidateMultiplierForProfile(profile), false)
	maxSecsPerGrammar := strictInt(realCorpusMaxSecsPerGramEnv, defaultMaxSecondsPerGrammar(profile), false)
	parseTimeout, err := realCorpusParseTimeout(profile)
	if err != nil {
		t.Fatalf("parse real-corpus timeout: %v", err)
	}
	parseTimeoutMicros := realCorpusTimeoutMicros(parseTimeout)
	maxGrammars := strictInt(realCorpusMaxGrammarsEnv, 0, true)
	requireParity := getenvBool(realCorpusRequireParityEnv)
	updateRatchet := getenvBool(realCorpusRatchetUpdateEnv)
	rebaseRatchet := getenvBool(realCorpusRatchetRebaseEnv)
	allowPartial := getenvBool(realCorpusAllowPartialEnv)
	collectCfg := realCorpusCollectConfig{
		TargetEligible:      maxCases,
		MaxSampleBytes:      maxSampleBytes,
		CandidateMultiplier: candidateMult,
		Profile:             profile,
	}

	floorsPath := strings.TrimSpace(os.Getenv(realCorpusFloorsPathEnv))
	if floorsPath == "" {
		floorsPath = defaultRealCorpusFloorsPath()
	}
	floorFile, foundFloors, err := loadRealCorpusFloorFile(floorsPath)
	if err != nil {
		t.Fatalf("load floor file %s: %v", floorsPath, err)
	}
	if floorFile.Metrics == nil {
		floorFile.Metrics = map[string]realCorpusMetrics{}
	}
	if !updateRatchet && foundFloors {
		if floorFile.MaxCases > 0 && maxCases < floorFile.MaxCases {
			t.Fatalf("max cases %d is below ratchet floor file max_cases=%d; increase %s or regenerate floors", maxCases, floorFile.MaxCases, realCorpusMaxCasesEnv)
		}
		if floorFile.MaxSampleB > 0 && maxSampleBytes < floorFile.MaxSampleB {
			t.Fatalf("max sample bytes %d is below ratchet floor file max_sample_bytes=%d; increase %s or regenerate floors", maxSampleBytes, floorFile.MaxSampleB, realCorpusMaxSampleBytesEnv)
		}
		floorProfile := floorProfileOrSmoke(floorFile.Profile)
		if profileStrength(profile) < profileStrength(floorProfile) {
			t.Fatalf("profile %q is weaker than ratchet floor profile %q; set %s=%s (or stronger) or regenerate floors",
				profile, floorProfile, realCorpusProfileEnv, floorProfile)
		}
	}

	onlySet, skipSet, selErr := parseRealCorpusSelection(os.Getenv(realCorpusOnlyEnv), os.Getenv(realCorpusSkipEnv), knownParityGrammarNames())
	if selErr != nil {
		t.Fatalf("invalid real-corpus selection: %v", selErr)
	}
	onlyNames := make([]string, 0, len(onlySet))
	for name := range onlySet {
		onlyNames = append(onlyNames, name)
	}
	sort.Strings(onlyNames)
	skipNames := make([]string, 0, len(skipSet))
	for name := range skipSet {
		skipNames = append(skipNames, name)
	}
	sort.Strings(skipNames)
	explicitOnly := len(onlySet) > 0
	var selectedNames []string
	if explicitOnly {
		selectedNames = onlyNames
	} else {
		for _, g := range importParityGrammars {
			if !skipSet[g.name] {
				selectedNames = append(selectedNames, g.name)
			}
		}
	}

	testedGrammars := 0
	var discoveredNames, attemptedNames, completedNames []string
	failedRequired := false
	totalEligible := 0
	totalNoError := 0
	totalSExprParity := 0
	totalDeepParity := 0
	observed := map[string]realCorpusMetrics{}

	for _, g := range importParityGrammars {
		if skipSet[g.name] {
			continue
		}
		if len(onlySet) > 0 && !onlySet[g.name] {
			continue
		}
		if maxGrammars > 0 && testedGrammars >= maxGrammars {
			break
		}

		repoRoot := parityGrammarRepoRoot(g, root)
		if repoRoot == "" {
			continue
		}
		discoveredNames = append(discoveredNames, g.name)
		// Split-grammar repos (tree-sitter-markdown, tree-sitter-xml, ...)
		// nest each grammar's corpus beside its grammar.json rather than at
		// the repo top; probe the grammar's own directory first and fall
		// back to the repo root.
		collectRoot := repoRoot
		if jp := remapParityCorpusPath(g.jsonPath, root); jp != "" {
			if grammarDir := filepath.Dir(filepath.Dir(jp)); grammarDir != repoRoot {
				if info, statErr := os.Stat(grammarDir); statErr == nil && info.IsDir() {
					collectRoot = grammarDir
				}
			}
		}
		candidates := collectGrammarCorpusCandidates(t, collectRoot, collectCfg)
		if len(candidates) == 0 && collectRoot != repoRoot {
			candidates = collectGrammarCorpusCandidates(t, repoRoot, collectCfg)
		}
		if len(candidates) == 0 {
			continue
		}
		logRealCorpusDiag("after_collect_candidates", g.name,
			"repo=%s candidates=%d profile=%s maxCases=%d maxSampleBytes=%d",
			repoRoot, len(candidates), profile, maxCases, maxSampleBytes)

		testedGrammars++
		attemptedNames = append(attemptedNames, g.name)
		g := g
		if !t.Run(g.name, func(t *testing.T) {
			timeout := g.genTimeout
			if timeout == 0 {
				timeout = 30 * time.Second
			}
			timeout, err := realCorpusGenerateTimeout(g.name, timeout)
			if err != nil {
				t.Fatalf("generate timeout override: %v", err)
			}
			logRealCorpusDiag("subtest_start", g.name, "timeout=%s jsonPath=%s path=%s", timeout, g.jsonPath, g.path)
			gram, err := importParityGrammarSourceAt(g, root)
			if err != nil {
				t.Fatalf("import failed: %v", err)
			}
			logRealCorpusDiag("after_import", g.name,
				"rules=%d extras=%d externals=%d conflicts=%d inline=%d supertypes=%d",
				len(gram.Rules), len(gram.Extras), len(gram.Externals), len(gram.Conflicts), len(gram.Inline), len(gram.Supertypes))

			if getenvBool("GTS_GRAMMARGEN_LR_SPLIT") {
				// LR splitting hurts JS/TS: the split states introduce new
				// conflicts that break parsing (JS 23→24, TS 17→24 without).
				switch g.name {
				case "javascript", "typescript", "tsx":
					// skip — LR splitting harmful
				default:
					gram.EnableLRSplitting = true
				}
			}
			// Enable binary repeat mode for validated grammars that benefit
			// from tree-sitter's upstream repeat lowering shape.
			switch g.name {
			case "graphql", "json", "regex", "toml", "scheme",
				"csv", "git_rebase", "pem", "eds", "forth",
				"comment", "eex", "dot", "todotxt", "ssh_config",
				"properties", "proto", "requirements", "json5",
				"gitattributes", "git_config", "ini",
				"python":
				gram.BinaryRepeatMode = true
			}

			logRealCorpusDiag("before_generate", g.name, "timeout=%s", timeout)
			genLang, err := generateWithTimeout(gram, timeout)
			if err != nil {
				t.Fatalf("generate failed: %v", err)
			}
			logRealCorpusDiag("after_generate", g.name,
				"symbols=%d states=%d tokens=%d externalSymbols=%d parseActions=%d",
				genLang.SymbolCount, genLang.StateCount, genLang.TokenCount, len(genLang.ExternalSymbols), len(genLang.ParseActions))
			refLang := g.blobFunc()
			logRealCorpusDiag("after_ref_blob", g.name,
				"symbols=%d states=%d tokens=%d externalSymbols=%d parseActions=%d",
				refLang.SymbolCount, refLang.StateCount, refLang.TokenCount, len(refLang.ExternalSymbols), len(refLang.ParseActions))
			adaptExternalScanner(refLang, genLang)
			logRealCorpusDiag("after_adapt_scanner", g.name,
				"genExternalScanner=%t refExternalScanner=%t genExternalLexRows=%d refExternalLexRows=%d",
				genLang.ExternalScanner != nil, refLang.ExternalScanner != nil,
				len(genLang.ExternalLexStates), len(refLang.ExternalLexStates))

			genParser := gotreesitter.NewParser(genLang)
			refParser := gotreesitter.NewParser(refLang)
			if parseTimeoutMicros > 0 {
				genParser.SetTimeoutMicros(parseTimeoutMicros)
				refParser.SetTimeoutMicros(parseTimeoutMicros)
			}
			logRealCorpusDiag("after_parser_init", g.name, "candidates=%d parse_timeout=%s", len(candidates), parseTimeout)

			metrics := realCorpusMetrics{}
			mismatchLogs := 0
			divCategoryCounts := map[string]int{}
			seen := 0
			grammarDeadline := time.Time{}
			if maxSecsPerGrammar > 0 {
				grammarDeadline = time.Now().Add(time.Duration(maxSecsPerGrammar) * time.Second)
			}

			for i, cand := range candidates {
				if i == 0 {
					logRealCorpusDiag("before_first_parse", g.name,
						"source=%s path=%s size=%d",
						cand.Source, cand.Path, len(cand.Text))
				}
				if maxSecsPerGrammar > 0 && time.Now().After(grammarDeadline) && metrics.Eligible > 0 {
					t.Logf("real-corpus: stopping early at sample %d due grammar time budget (%ds)", i, maxSecsPerGrammar)
					break
				}
				seen++
				stop := false
				func() {
					srcBytes := []byte(cand.Text)
					genTree, genErr := genParser.ParseStrict(srcBytes)
					refTree, refErr := refParser.ParseStrict(srcBytes)
					if genTree != nil {
						defer genTree.Release()
					}
					if refTree != nil {
						defer refTree.Release()
					}

					// Reference eligibility is structural (A8-09), not substring based.
					if !cleanParityParse(refTree, refErr) {
						if mismatchLogs < 25 {
							mismatchLogs++
							refStop := realCorpusParseStopReason(refErr)
							t.Logf("real-corpus: skipping sample %d (%s:%s) reference not clean (stop=%s err=%v)", i, cand.Source, cand.Path, refStop, refErr)
						}
						return
					}
					refRoot := refTree.RootNode()
					const maxSafeDepth = 2000
					refSexp := safeSExpr(refRoot, refLang, maxSafeDepth)
					if refSexp == "" {
						t.Logf("real-corpus: skipping sample %d (%s:%s) — reference tree too large or deep to serialize", i, cand.Source, cand.Path)
						return
					}
					metrics.Eligible++
					if metrics.Eligible >= maxCases {
						stop = true
					}
					// Strict verdict scoring (A8-07/A8-14): exact S-expression
					// credit and strict deep credit are separate; a deep pass
					// no longer upgrades S-expression parity.
					score := scoreParityPair(genTree, genErr, genLang, refTree, refErr, refLang)
					var genRoot *gotreesitter.Node
					if genTree != nil {
						genRoot = genTree.RootNode()
					}
					if !score.GenClean {
						if mismatchLogs < 25 {
							mismatchLogs++
							genStop := realCorpusParseStopReason(genErr)
							t.Logf("sample %d (%s:%s) generated not clean on clean ref (side=%s stop=%s err=%v incomplete=%v)", i, cand.Source, cand.Path, score.FailSide, genStop, genErr, score.Incomplete)
							if genTree != nil && getenvBool(realCorpusDiagEnv) {
								t.Logf("  gen-runtime: %s", genTree.ParseRuntime().Summary())
							}
							if genRoot != nil {
								genSexp := safeSExpr(genRoot, genLang, maxSafeDepth)
								srcDump := cand.Text
								if len(srcDump) > 500 {
									srcDump = srcDump[:500] + "..."
								}
								t.Logf("  gen-error-src[%d bytes]: %q", len(cand.Text), srcDump)
								t.Logf("  gen-sexpr: %s ref-sexpr: %s", genSexp[:min(len(genSexp), 200)], refSexp[:min(len(refSexp), 400)])
							}
						}
						return
					}
					metrics.NoError++
					if score.SExprParity {
						metrics.SExprParity++
					}
					if score.DeepParity {
						metrics.DeepParity++
					}
					divs := score.Divs
					if len(divs) > 0 {
						divCategoryCounts[divs[0].Category]++
					}
					if len(divs) > 0 {
						if mismatchLogs < 25 {
							mismatchLogs++
							t.Logf("sample %d (%s:%s) deep mismatch: %s", i, cand.Source, cand.Path, divs[0].String())
							if divs[0].Category == "type" && (divs[0].GenValue == "" || divs[0].RefValue == "") {
								t.Logf("  root-diag: genRoot.symbol=%d genRoot.Type=%q refRoot.symbol=%d refRoot.Type=%q genSymNames=%d",
									genRoot.Symbol(), genRoot.Type(genLang), refRoot.Symbol(), refRoot.Type(refLang), len(genLang.SymbolNames))
							}
							if divs[0].Category == "childCount" {
								logChildCountDiag(t, divs[0], genRoot, refRoot, genLang, refLang)
							}
							// Dump all divergences with source text for type mismatches
							for di, dv := range divs {
								if di >= 10 {
									break
								}
								t.Logf("  div[%d]: %s", di, dv.String())
								// Walk the path to find the divergent nodes and dump source
								genN := findNodeByPath(genRoot, genLang, dv.Path)
								refN := findNodeByPath(refRoot, refLang, dv.Path)
								if genN != nil {
									start := genN.StartByte()
									end := genN.EndByte()
									if int(end) <= len(cand.Text) && (end-start) < 200 {
										t.Logf("  gen-src[%d:%d]: %q", start, end, cand.Text[start:end])
									}
									t.Logf("  gen-sexpr: %s", safeSExpr(genN, genLang, 100))
								}
								if refN != nil {
									start := refN.StartByte()
									end := refN.EndByte()
									if int(end) <= len(cand.Text) && (end-start) < 200 {
										t.Logf("  ref-src[%d:%d]: %q", start, end, cand.Text[start:end])
									}
									t.Logf("  ref-sexpr: %s", safeSExpr(refN, refLang, 100))
								}
							}
						}
					}
				}()
				if stop {
					break
				}
			}

			if metrics.Eligible == 0 {
				t.Errorf("no clean reference samples in extracted corpus set for %s", g.name)
				return
			}

			if !updateRatchet && len(floorFile.Metrics) > 0 {
				floor, ok := floorFile.Metrics[g.name]
				if !ok {
					t.Errorf("missing ratchet floor for grammar %q in %s", g.name, floorsPath)
				} else {
					enforceRealCorpusRatchet(t, floor, metrics)
				}
			}

			observed[g.name] = metrics
			completedNames = append(completedNames, g.name)
			totalEligible += metrics.Eligible
			totalNoError += metrics.NoError
			totalSExprParity += metrics.SExprParity
			totalDeepParity += metrics.DeepParity

			// When childCount divergences are the dominant issue, dump
			// ChildCount comparison of parse actions between gen and ref.
			if ccCount := divCategoryCounts["childCount"]; ccCount > 0 && ccCount >= divCategoryCounts["type"] {
				logReduceActionDiff(t, g.name, genLang, refLang, 10)
			}

			divSummary := ""
			if len(divCategoryCounts) > 0 {
				parts := make([]string, 0, len(divCategoryCounts))
				for cat, cnt := range divCategoryCounts {
					parts = append(parts, fmt.Sprintf("%s=%d", cat, cnt))
				}
				sort.Strings(parts)
				divSummary = " divs=[" + strings.Join(parts, ",") + "]"
			}
			// Release parse trees from this grammar's sample loop.
			genParser = nil
			refParser = nil
			genLang = nil
			refLang = nil
			logRealCorpusDiag("after_release", g.name, "eligible=%d seen=%d", metrics.Eligible, seen)

			t.Logf("real-corpus[%s]: no-error %d/%d, sexpr parity %d/%d, deep parity %d/%d%s (requireParity=%v, seen=%d/%d)",
				profile,
				metrics.NoError, metrics.Eligible,
				metrics.SExprParity, metrics.Eligible,
				metrics.DeepParity, metrics.Eligible,
				divSummary,
				requireParity, seen, len(candidates))
			if requireParity &&
				(metrics.NoError != metrics.Eligible ||
					metrics.SExprParity != metrics.Eligible ||
					metrics.DeepParity != metrics.Eligible) {
				t.Errorf("real-corpus[%s] required parity failed: no-error %d/%d, sexpr parity %d/%d, deep parity %d/%d%s",
					profile,
					metrics.NoError, metrics.Eligible,
					metrics.SExprParity, metrics.Eligible,
					metrics.DeepParity, metrics.Eligible,
					divSummary)
			}
		}) {
			failedRequired = true
		}
		// Force GC between grammars to release large LR/DFA tables.
		runtime.GC()
	}

	_ = discoveredNames
	_ = attemptedNames
	coverageErr := validateRealCorpusCoverage(selectedNames, completedNames, explicitOnly)
	if testedGrammars == 0 {
		if coverageErr == nil {
			coverageErr = fmt.Errorf("no grammar repos with corpus samples found under %s", root)
		}
	}
	if !updateRatchet && len(floorFile.Metrics) > 0 && !allowPartial {
		for grammarName := range floorFile.Metrics {
			if _, ok := observed[grammarName]; !ok {
				t.Errorf("ratchet floor grammar %q not exercised in this run (set %s=1 to allow partial runs)", grammarName, realCorpusAllowPartialEnv)
			}
		}
	}
	var ratchetErr error
	if updateRatchet && coverageErr == nil {
		cfg := realCorpusRatchetConfig{
			Profile: string(profile), MaxCases: maxCases, MaxSampleBytes: maxSampleBytes,
			Rebase: rebaseRatchet, Only: onlyNames, Skip: skipNames, MaxGrammars: maxGrammars,
			FailedRequired: failedRequired,
		}
		next, err := computeRealCorpusRatchetUpdate(floorFile, cfg, selectedNames, completedNames, observed, root, time.Now().UTC().Format(time.RFC3339), gitHeadShortSHA(12))
		if err != nil {
			ratchetErr = err
		} else if err := writeRealCorpusFloorFile(floorsPath, next); err != nil {
			ratchetErr = fmt.Errorf("write floor file %s: %w", floorsPath, err)
		} else {
			t.Logf("updated ratchet floor file: %s", floorsPath)
		}
	}
	t.Logf("REAL CORPUS SUMMARY: profile=%s grammars=%d eligible=%d no-error=%d sexpr_parity=%d deep_parity=%d requireParity=%v ratchetUpdate=%v ratchetRebase=%v maxCases=%d maxSampleBytes=%d parseTimeout=%s selected=%d discovered=%d attempted=%d completed=%d",
		profile, testedGrammars, totalEligible, totalNoError, totalSExprParity, totalDeepParity,
		requireParity, updateRatchet, rebaseRatchet, maxCases, maxSampleBytes, parseTimeout, len(selectedNames), len(discoveredNames), len(attemptedNames), len(completedNames))
	if coverageErr != nil {
		t.Fatalf("%v (selected=%v completed=%v)", coverageErr, selectedNames, completedNames)
	}
	if ratchetErr != nil {
		t.Fatalf("ratchet update refused: %v", ratchetErr)
	}
}

func enforceRealCorpusRatchet(t *testing.T, floor, cur realCorpusMetrics) {
	t.Helper()
	if cur.Eligible < floor.Eligible {
		t.Errorf("ratchet regression eligible: %d < floor %d", cur.Eligible, floor.Eligible)
	}
	if cur.NoError < floor.NoError {
		t.Errorf("ratchet regression no-error: %d < floor %d", cur.NoError, floor.NoError)
	}
	if cur.SExprParity < floor.SExprParity {
		t.Errorf("ratchet regression sexpr parity: %d < floor %d", cur.SExprParity, floor.SExprParity)
	}
	if cur.DeepParity < floor.DeepParity {
		t.Errorf("ratchet regression deep parity: %d < floor %d", cur.DeepParity, floor.DeepParity)
	}
	if floor.Eligible > 0 && cur.Eligible > 0 {
		if cur.NoError*floor.Eligible < floor.NoError*cur.Eligible {
			t.Errorf("ratchet regression no-error ratio: %d/%d < floor %d/%d", cur.NoError, cur.Eligible, floor.NoError, floor.Eligible)
		}
		if cur.SExprParity*floor.Eligible < floor.SExprParity*cur.Eligible {
			t.Errorf("ratchet regression sexpr parity ratio: %d/%d < floor %d/%d", cur.SExprParity, cur.Eligible, floor.SExprParity, floor.Eligible)
		}
		if cur.DeepParity*floor.Eligible < floor.DeepParity*cur.Eligible {
			t.Errorf("ratchet regression deep parity ratio: %d/%d < floor %d/%d", cur.DeepParity, cur.Eligible, floor.DeepParity, floor.Eligible)
		}
	}
}

func realCorpusGenerateTimeout(grammarName string, base time.Duration) (time.Duration, error) {
	if raw := strings.TrimSpace(os.Getenv(realCorpusGenerateTimeoutEnv)); raw != "" {
		override, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("parse %s=%q: %w", realCorpusGenerateTimeoutEnv, raw, err)
		}
		return override, nil
	}
	return base, nil
}

func realCorpusParseTimeout(profile realCorpusProfile) (time.Duration, error) {
	if raw := strings.TrimSpace(os.Getenv(realCorpusParseTimeoutEnv)); raw != "" {
		override, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("parse %s=%q: %w", realCorpusParseTimeoutEnv, raw, err)
		}
		return override, nil
	}
	return defaultRealCorpusParseTimeout(profile), nil
}

func defaultRealCorpusParseTimeout(profile realCorpusProfile) time.Duration {
	switch profile {
	case realCorpusProfileSmoke:
		return 5 * time.Second
	case realCorpusProfileBalanced:
		return 15 * time.Second
	default:
		return 30 * time.Second
	}
}

func realCorpusTimeoutMicros(timeout time.Duration) uint64 {
	if timeout <= 0 {
		return 0
	}
	micros := timeout / time.Microsecond
	if micros <= 0 {
		return 1
	}
	return uint64(micros)
}

func realCorpusParseStopReason(err error) gotreesitter.ParseStopReason {
	var stopped *gotreesitter.ParseStoppedEarlyError
	if errors.As(err, &stopped) {
		return stopped.Reason
	}
	return gotreesitter.ParseStopNone
}

func realCorpusParseStopActive(reason gotreesitter.ParseStopReason) bool {
	switch reason {
	case gotreesitter.ParseStopTimeout, gotreesitter.ParseStopCancelled:
		return true
	default:
		return false
	}
}

func parseRealCorpusProfile(raw string) realCorpusProfile {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(realCorpusProfileAggressive):
		return realCorpusProfileAggressive
	case string(realCorpusProfileSmoke):
		return realCorpusProfileSmoke
	case string(realCorpusProfileBalanced):
		return realCorpusProfileBalanced
	default:
		return realCorpusProfileAggressive
	}
}

func floorProfileOrSmoke(raw string) realCorpusProfile {
	if strings.TrimSpace(raw) == "" {
		return realCorpusProfileSmoke
	}
	return parseRealCorpusProfile(raw)
}

func profileStrength(p realCorpusProfile) int {
	switch p {
	case realCorpusProfileSmoke:
		return 1
	case realCorpusProfileBalanced:
		return 2
	default:
		return 3
	}
}

func defaultMaxCasesForProfile(p realCorpusProfile) int {
	switch p {
	case realCorpusProfileSmoke:
		return 8
	case realCorpusProfileBalanced:
		return 16
	default:
		return 30
	}
}

func defaultMaxSampleBytesForProfile(p realCorpusProfile) int {
	switch p {
	case realCorpusProfileSmoke:
		return 64 * 1024
	case realCorpusProfileBalanced:
		return 256 * 1024
	default:
		return 512 * 1024
	}
}

func defaultCandidateMultiplierForProfile(p realCorpusProfile) int {
	switch p {
	case realCorpusProfileSmoke:
		return 6
	case realCorpusProfileBalanced:
		return 10
	default:
		return 14
	}
}

func defaultMaxSecondsPerGrammar(p realCorpusProfile) int {
	// Unlimited by default for deterministic ratchet behavior. Set
	// GTS_GRAMMARGEN_REAL_CORPUS_MAX_SECONDS_PER_GRAMMAR to cap runtime in
	// exploratory runs.
	_ = p
	return 0
}

func logRealCorpusDiag(stage, grammar, format string, args ...any) {
	if !getenvBool(realCorpusDiagEnv) {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr,
		"real-corpus-diag stage=%s grammar=%s heap_alloc_mb=%d heap_sys_mb=%d heap_objects=%d stack_sys_mb=%d sys_mb=%d gc=%d %s\n",
		stage,
		grammar,
		ms.HeapAlloc/(1<<20),
		ms.HeapSys/(1<<20),
		ms.HeapObjects,
		ms.StackSys/(1<<20),
		ms.Sys/(1<<20),
		ms.NumGC,
		msg,
	)
}

func defaultRealCorpusFloorsPath() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "grammargen/testdata/real_corpus_parity_floors.json"
	}
	return filepath.Join(filepath.Dir(file), "testdata", "real_corpus_parity_floors.json")
}

func loadRealCorpusFloorFile(path string) (realCorpusFloorFile, bool, error) {
	var out realCorpusFloorFile
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			out.Version = realCorpusFloorsFileVersion
			out.Metrics = map[string]realCorpusMetrics{}
			return out, false, nil
		}
		return out, false, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, false, err
	}
	if out.Metrics == nil {
		out.Metrics = map[string]realCorpusMetrics{}
	}
	if out.Version == 0 {
		out.Version = realCorpusFloorsFileVersion
	}
	if err := validateRealCorpusFloorFile(out); err != nil {
		return out, false, err
	}
	return out, true, nil
}

func validateRealCorpusFloorFile(f realCorpusFloorFile) error {
	if f.MaxCases <= 0 {
		return nil
	}
	for grammarName, metrics := range f.Metrics {
		if metrics.Eligible > f.MaxCases {
			return fmt.Errorf(
				"grammar %q eligible floor %d exceeds max_cases %d",
				grammarName,
				metrics.Eligible,
				f.MaxCases,
			)
		}
	}
	return nil
}

// writeRealCorpusFloorFile installs a floor file atomically (A8-11):
// validate, write a same-directory temp file, reload-validate it through
// the loader, then rename. The destination is untouched on any failure.
func writeRealCorpusFloorFile(path string, f realCorpusFloorFile) error {
	if err := validateRealCorpusFloorFile(f); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".real-corpus-floors-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, _, err := loadRealCorpusFloorFile(tmpPath); err != nil {
		return fmt.Errorf("validate temp floor file: %w", err)
	}
	return os.Rename(tmpPath, path)
}

func gitHeadShortSHA(n int) string {
	if n <= 0 {
		n = 12
	}
	out, err := exec.Command("git", "rev-parse", "--short="+strconv.Itoa(n), "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func parityGrammarRepoRoot(g importParityGrammar, root string) string {
	for _, p := range []string{g.jsonPath, g.path} {
		if p == "" {
			continue
		}
		p = remapParityCorpusPath(p, root)
		rel, err := filepath.Rel(root, p)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "../") || rel == ".." {
			continue
		}
		parts := strings.Split(rel, "/")
		if len(parts) == 0 || parts[0] == "." || parts[0] == "" {
			continue
		}
		repoRoot := filepath.Join(root, parts[0])
		if info, statErr := os.Stat(repoRoot); statErr == nil && info.IsDir() {
			return repoRoot
		}
	}
	return ""
}

func importParityGrammarSource(g importParityGrammar) (*Grammar, error) {
	return importParityGrammarSourceAt(g, "")
}

// importParityGrammarSourceAt resolves the grammar source against a corpus
// root that may differ from the legacy /tmp/grammar_parity location the
// importParityGrammars table hardcodes.
func importParityGrammarSourceAt(g importParityGrammar, root string) (*Grammar, error) {
	if g.jsonPath != "" {
		source, err := os.ReadFile(fallbackParitySeedPath(remapParityCorpusPath(g.jsonPath, root)))
		if err != nil {
			return nil, fmt.Errorf("read grammar.json: %w", err)
		}
		return ImportGrammarJSON(source)
	}
	source, err := os.ReadFile(fallbackParitySeedPath(remapParityCorpusPath(g.path, root)))
	if err != nil {
		return nil, fmt.Errorf("read grammar.js: %w", err)
	}
	return ImportGrammarJS(source)
}

// remapParityCorpusPath rewrites the legacy /tmp/grammar_parity/ prefix onto
// the configured corpus root so the corpus can live at a durable location
// (GTS_GRAMMARGEN_REAL_CORPUS_ROOT). Paths outside the legacy root and the
// legacy root itself pass through unchanged.
func remapParityCorpusPath(path, root string) string {
	const legacyRoot = "/tmp/grammar_parity"
	if root == "" || root == legacyRoot || path == "" {
		return path
	}
	if !strings.HasPrefix(path, legacyRoot+"/") {
		return path
	}
	return filepath.Join(root, strings.TrimPrefix(path, legacyRoot+"/"))
}

func fallbackParitySeedPath(path string) string {
	if _, err := os.Stat(path); err == nil || !strings.HasPrefix(path, "/tmp/grammar_parity/") {
		return path
	}
	relSeedPath := filepath.Join(".parity_seed", strings.TrimPrefix(path, "/tmp/grammar_parity/"))
	if _, err := os.Stat(relSeedPath); err == nil {
		return relSeedPath
	}
	parentSeedPath := filepath.Join("..", relSeedPath)
	if _, err := os.Stat(parentSeedPath); err == nil {
		return parentSeedPath
	}
	return path
}

func collectGrammarCorpusCandidates(t *testing.T, repoRoot string, cfg realCorpusCollectConfig) []realCorpusSampleCandidate {
	t.Helper()
	if cfg.TargetEligible <= 0 {
		cfg.TargetEligible = defaultMaxCasesForProfile(cfg.Profile)
	}
	if cfg.MaxSampleBytes <= 0 {
		cfg.MaxSampleBytes = defaultMaxSampleBytesForProfile(cfg.Profile)
	}
	if cfg.CandidateMultiplier <= 0 {
		cfg.CandidateMultiplier = defaultCandidateMultiplierForProfile(cfg.Profile)
	}

	corpusDirs := existingCorpusDirs(repoRoot)
	rawDirs := existingGrammarSampleDirs(repoRoot, corpusDirs)

	corpusFiles := walkSampleFiles(corpusDirs)
	rawFiles := walkSampleFiles(rawDirs)

	seen := map[string]struct{}{}
	cands := make([]realCorpusSampleCandidate, 0, cfg.TargetEligible*cfg.CandidateMultiplier)
	for _, path := range corpusFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		extracted := extractTreeSitterCorpusInputs(data)
		for _, sample := range extracted {
			if c, ok := newCandidate(sample, path, realCorpusSourceCorpusBlock, cfg.MaxSampleBytes, seen); ok {
				cands = append(cands, c)
			}
		}
		// Only treat corpus file as raw input when no corpus block could be extracted.
		if len(extracted) == 0 {
			if c, ok := newCandidate(string(data), path, realCorpusSourceCorpusRaw, cfg.MaxSampleBytes, seen); ok {
				cands = append(cands, c)
			}
		}
	}
	for _, path := range rawFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if c, ok := newCandidate(string(data), path, realCorpusSourceRepoRaw, cfg.MaxSampleBytes, seen); ok {
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		return nil
	}

	limit := cfg.TargetEligible * cfg.CandidateMultiplier
	sortRealCorpusCandidates(cands, cfg.Profile)
	if len(cands) > limit {
		cands = cands[:limit]
	}
	return cands
}

func existingCorpusDirs(repoRoot string) []string {
	return existingDirs([]string{
		filepath.Join(repoRoot, "test", "corpus"),
		filepath.Join(repoRoot, "tests", "corpus"),
		filepath.Join(repoRoot, "corpus"),
	})
}

func existingGrammarSampleDirs(repoRoot string, corpusDirs []string) []string {
	candidates := []string{
		filepath.Join(repoRoot, "examples"),
		filepath.Join(repoRoot, "example"),
		filepath.Join(repoRoot, "samples"),
		filepath.Join(repoRoot, "sample"),
		filepath.Join(repoRoot, "fixtures"),
		filepath.Join(repoRoot, "test", "highlight"),
		filepath.Join(repoRoot, "tests", "highlight"),
		filepath.Join(repoRoot, "test", "highlights"),
		filepath.Join(repoRoot, "tests", "highlights"),
		filepath.Join(repoRoot, "test", "fixtures"),
		filepath.Join(repoRoot, "tests", "fixtures"),
	}
	return existingDirs(candidates)
}

func existingDirs(dirs []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		out = append(out, dir)
	}
	return out
}

func walkSampleFiles(dirs []string) []string {
	out := make([]string, 0, 256)
	for _, dir := range dirs {
		scanned := 0
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "target" || name == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			scanned++
			if scanned > maxRealCorpusWalkFiles {
				return fs.SkipAll
			}
			out = append(out, path)
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func newCandidate(text, path string, source realCorpusSampleSource, maxSampleBytes int, seen map[string]struct{}) (realCorpusSampleCandidate, bool) {
	// Some vendored fixture bundles flatten nested paths into '%' encoded names
	// and can produce pathological parse costs with little additional signal.
	if source == realCorpusSourceRepoRaw && strings.Contains(path, "%") {
		return realCorpusSampleCandidate{}, false
	}
	// The tree-sitter-c-sharp highlighter baseline is a synthetic aggregate of
	// many unrelated constructs plus caret assertion comments. Keep focused
	// highlight fixtures in the corpus, but avoid letting this one all-in-one
	// stress file dominate the per-grammar real-corpus gate.
	if source == realCorpusSourceRepoRaw && strings.HasSuffix(filepath.ToSlash(path), "/test/highlight/baseline.cs") {
		return realCorpusSampleCandidate{}, false
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" || len(trimmed) > maxSampleBytes || !utf8.ValidString(normalized) || strings.ContainsRune(normalized, '\x00') {
		return realCorpusSampleCandidate{}, false
	}
	if _, ok := seen[trimmed]; ok {
		return realCorpusSampleCandidate{}, false
	}
	seen[trimmed] = struct{}{}
	// Ensure trailing newline — most grammars expect EOF after final \n,
	// and real source files almost universally end with one. Corpus block
	// extraction strips trailing newlines, causing parse failures in
	// grammars that require them (gomod, make, etc.).
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	return realCorpusSampleCandidate{
		Text:   normalized,
		Trim:   trimmed,
		Size:   len(trimmed),
		Source: source,
		Path:   path,
	}, true
}

func sortRealCorpusCandidates(cands []realCorpusSampleCandidate, profile realCorpusProfile) {
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		as := sourceRank(profile, a.Source)
		bs := sourceRank(profile, b.Source)
		if as != bs {
			return as < bs
		}
		switch profile {
		case realCorpusProfileSmoke:
			if a.Size != b.Size {
				return a.Size < b.Size
			}
		case realCorpusProfileBalanced:
			// Balanced: prioritize corpus block tests first, then larger files.
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		default:
			// Aggressive: maximize stress by preferring larger inputs.
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Trim < b.Trim
	})
}

func sourceRank(profile realCorpusProfile, source realCorpusSampleSource) int {
	switch profile {
	case realCorpusProfileSmoke:
		switch source {
		case realCorpusSourceCorpusBlock:
			return 0
		case realCorpusSourceCorpusRaw:
			return 1
		default:
			return 2
		}
	case realCorpusProfileBalanced:
		switch source {
		case realCorpusSourceCorpusBlock:
			return 0
		case realCorpusSourceRepoRaw:
			return 1
		default:
			return 2
		}
	default:
		switch source {
		case realCorpusSourceRepoRaw:
			return 0
		case realCorpusSourceCorpusRaw:
			return 1
		default:
			return 2
		}
	}
}

func extractTreeSitterCorpusInputs(data []byte) []string {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	out := make([]string, 0, 8)

	for i := 0; i < len(lines); {
		if !isEqualsFence(lines[i]) {
			i++
			continue
		}
		// Skip title block.
		i++
		for i < len(lines) && !isEqualsFence(lines[i]) {
			i++
		}
		if i >= len(lines) {
			break
		}
		// After second fence, parse source until --- separator.
		i++
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		start := i
		for i < len(lines) && !isDashFence(lines[i]) {
			i++
		}
		if i > start {
			src := strings.Trim(strings.Join(lines[start:i], "\n"), "\n")
			if strings.TrimSpace(src) != "" {
				out = append(out, src)
			}
		}
		if i < len(lines) {
			i++
		}
	}
	return out
}

func isEqualsFence(line string) bool {
	s := strings.TrimSpace(line)
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != '=' {
			return false
		}
	}
	return true
}

func isDashFence(line string) bool {
	s := strings.TrimSpace(line)
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != '-' {
			return false
		}
	}
	return true
}

func getenvInt(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// safeSExpr calls n.SExpr with a recursion depth guard. If the tree is deeper
// than maxDepth named nodes, it returns "" to signal "too deep to serialize".
// This prevents goroutine stack overflow on pathologically deep trees (e.g.
// HCL's 189K-deep recursive parse tree).
func safeSExpr(n *gotreesitter.Node, lang *gotreesitter.Language, maxDepth int) string {
	if n == nil || lang == nil {
		return ""
	}
	const maxNodes = 50_000
	const maxChars = 2 * 1024 * 1024
	visited := 0
	var b strings.Builder
	var rec func(node *gotreesitter.Node, depth int) bool
	rec = func(node *gotreesitter.Node, depth int) bool {
		if node == nil || !node.IsNamed() {
			return true
		}
		visited++
		if visited > maxNodes || depth > maxDepth || b.Len() > maxChars {
			return false
		}
		name := node.Type(lang)
		b.WriteByte('(')
		b.WriteString(name)
		cc := node.ChildCount()
		if cc == 0 {
			b.WriteByte(')')
			return b.Len() <= maxChars
		}
		for i := 0; i < cc; i++ {
			child := node.Child(i)
			if child == nil || !child.IsNamed() {
				continue
			}
			b.WriteByte(' ')
			if !rec(child, depth+1) {
				return false
			}
		}
		b.WriteByte(')')
		return b.Len() <= maxChars
	}
	if !rec(n, 0) {
		return "" // signal: too deep
	}
	return b.String()
}

// stripSExprRoot removes the outermost S-expression wrapper, returning only
// the inner content. For example, "(program (x) (y))" → "(x) (y)" and
// "( (x) (y))" → "(x) (y)".
func stripSExprRoot(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return s
	}
	inner := s[1 : len(s)-1]
	// Skip the root type name (if any).
	inner = strings.TrimLeft(inner, " ")
	// Find first '(' which starts the first child.
	idx := strings.IndexByte(inner, '(')
	if idx < 0 {
		return strings.TrimSpace(inner)
	}
	// Everything before '(' is the root name + space. Skip it.
	return strings.TrimSpace(inner[idx:])
}

// childCountDiagStrings resolves a divergence to its two nodes (by
// structural indices when available, else by path) and lists their children.
func childCountDiagStrings(div parityDivergence, genRoot, refRoot *gotreesitter.Node, genLang, refLang *gotreesitter.Language) (string, []string, []string, bool) {
	var genNode, refNode *gotreesitter.Node
	if len(div.Indices) > 0 {
		genNode = findNodeByIndices(genRoot, div.Indices)
		refNode = findNodeByIndices(refRoot, div.Indices)
	}
	if genNode == nil || refNode == nil {
		genNode = findNodeByPath(genRoot, genLang, div.Path)
		refNode = findNodeByPath(refRoot, refLang, div.Path)
	}
	if genNode == nil || refNode == nil {
		return div.Path, nil, nil, false
	}
	childrenOf := func(n *gotreesitter.Node, lang *gotreesitter.Language) []string {
		out := make([]string, 0, n.ChildCount())
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c != nil {
				out = append(out, fmt.Sprintf("%s[%d:%d]", c.Type(lang), c.StartByte(), c.EndByte()))
			}
		}
		return out
	}
	return div.Path, childrenOf(genNode, genLang), childrenOf(refNode, refLang), true
}

// logChildCountDiag logs diagnostic info for a childCount divergence.
func logChildCountDiag(t *testing.T, div parityDivergence, genRoot, refRoot *gotreesitter.Node, genLang, refLang *gotreesitter.Language) {
	t.Helper()
	path, genChildren, refChildren, ok := childCountDiagStrings(div, genRoot, refRoot, genLang, refLang)
	if !ok {
		return
	}
	t.Logf("  cc-diag: path=%s genChildren=%d refChildren=%d", path, len(genChildren), len(refChildren))
	t.Logf("    gen-children: %v", genChildren)
	t.Logf("    ref-children: %v", refChildren)
}

// walkToPath resolves a diagnostic path; it delegates to findNodeByPath so
// there is a single occurrence-aware implementation (A8-41).
func walkToPath(root *gotreesitter.Node, lang *gotreesitter.Language, path string) *gotreesitter.Node {
	return findNodeByPath(root, lang, path)
}

// logReduceActionDiff compares reduce actions between gen and ref languages,
// logging symbol+ChildCount pairs that differ. This helps diagnose whether
// childCount divergences stem from production generation or parser runtime.
func logReduceActionDiff(t *testing.T, grammarName string, genLang, refLang *gotreesitter.Language, maxLog int) {
	t.Helper()

	// Collect gen reduce actions by symbol name.
	genReduces := map[string][]uint8{} // symName → list of ChildCounts
	for _, pa := range genLang.ParseActions {
		for _, a := range pa.Actions {
			if a.Type == gotreesitter.ParseActionReduce {
				name := ""
				if int(a.Symbol) < len(genLang.SymbolNames) {
					name = genLang.SymbolNames[a.Symbol]
				}
				genReduces[name] = appendUnique8(genReduces[name], a.ChildCount)
			}
		}
	}

	// Collect ref reduce actions by symbol name.
	refReduces := map[string][]uint8{}
	for _, pa := range refLang.ParseActions {
		for _, a := range pa.Actions {
			if a.Type == gotreesitter.ParseActionReduce {
				name := ""
				if int(a.Symbol) < len(refLang.SymbolNames) {
					name = refLang.SymbolNames[a.Symbol]
				}
				refReduces[name] = appendUnique8(refReduces[name], a.ChildCount)
			}
		}
	}

	// Compare and log differences.
	logged := 0
	for name, genCCs := range genReduces {
		if logged >= maxLog {
			break
		}
		refCCs, ok := refReduces[name]
		if !ok {
			continue // symbol only in gen
		}
		// Check if the CC sets differ.
		genSet := make(map[uint8]bool)
		for _, cc := range genCCs {
			genSet[cc] = true
		}
		refSet := make(map[uint8]bool)
		for _, cc := range refCCs {
			refSet[cc] = true
		}
		// Find CCs in ref but not gen.
		var missing []uint8
		for cc := range refSet {
			if !genSet[cc] {
				missing = append(missing, cc)
			}
		}
		// Find CCs in gen but not ref.
		var extra []uint8
		for cc := range genSet {
			if !refSet[cc] {
				extra = append(extra, cc)
			}
		}
		if len(missing) > 0 || len(extra) > 0 {
			vis := ""
			if int(0) < len(genLang.SymbolMetadata) {
				// Check visibility of this symbol in both.
				genVis := "?"
				refVis := "?"
				for i, sn := range genLang.SymbolNames {
					if sn == name && i < len(genLang.SymbolMetadata) {
						if genLang.SymbolMetadata[i].Visible {
							genVis = "V"
						} else {
							genVis = "-"
						}
						break
					}
				}
				for i, sn := range refLang.SymbolNames {
					if sn == name && i < len(refLang.SymbolMetadata) {
						if refLang.SymbolMetadata[i].Visible {
							refVis = "V"
						} else {
							refVis = "-"
						}
						break
					}
				}
				vis = fmt.Sprintf(" vis=gen:%s/ref:%s", genVis, refVis)
			}
			t.Logf("  reduce-diff[%s]: sym=%q gen-cc=%v ref-cc=%v missing=%v extra=%v%s",
				grammarName, name, genCCs, refCCs, missing, extra, vis)
			logged++
		}
	}
}

func appendUnique8(s []uint8, v uint8) []uint8 {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// rebuildRootSExpr constructs an SExpr for a node that is unnamed (so
// SExpr() returns "") by treating it as a named root with the given name.
// This lets the SExpr comparison match deep comparison's leniency when the
// ts2go reference blob has incorrect Named=false metadata on the root.
func rebuildRootSExpr(root *gotreesitter.Node, lang *gotreesitter.Language, rootName string) string {
	parts := make([]string, 0, root.ChildCount())
	for i := 0; i < root.ChildCount(); i++ {
		s := root.Child(i).SExpr(lang)
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return "(" + rootName + ")"
	}
	return "(" + rootName + " " + strings.Join(parts, " ") + ")"
}

func getenvBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// findNodeByPath resolves a breadcrumb path such as
// "root/expression_statement[1]" or "root/object/[3]".
//
// Segment forms: "type" selects the first named child of that type,
// "type[N]"/"type#N" selects the Nth named occurrence (0-based), and "[N]"
// selects absolute child N (anonymous children included). Malformed,
// negative, or out-of-range segments return nil explicitly (A8-41); a path
// never silently falls back to a different sibling.
func findNodeByPath(root *gotreesitter.Node, lang *gotreesitter.Language, path string) *gotreesitter.Node {
	if root == nil || path == "" {
		return nil
	}
	parseIndex := func(digits string) (int, bool) {
		if digits == "" {
			return 0, false
		}
		for _, r := range digits {
			if r < '0' || r > '9' {
				return 0, false
			}
		}
		n, err := strconv.Atoi(digits)
		return n, err == nil
	}
	absoluteChild := func(node *gotreesitter.Node, idx int) *gotreesitter.Node {
		if node == nil || idx < 0 || idx >= node.ChildCount() {
			return nil
		}
		return node.Child(idx)
	}
	parts := strings.Split(path, "/")
	cur := root
	for pi, part := range parts {
		if part == "" {
			return nil
		}
		if pi == 0 && part == "root" {
			continue
		}
		// Legacy tolerant form "root[N]": absolute child of the root.
		if pi == 0 && strings.HasPrefix(part, "root[") {
			if !strings.HasSuffix(part, "]") {
				return nil
			}
			idx, ok := parseIndex(part[len("root[") : len(part)-1])
			if !ok {
				return nil
			}
			cur = absoluteChild(cur, idx)
			if cur == nil {
				return nil
			}
			continue
		}
		// Absolute anonymous/named child index "[N]".
		if strings.HasPrefix(part, "[") {
			if !strings.HasSuffix(part, "]") {
				return nil
			}
			idx, ok := parseIndex(part[1 : len(part)-1])
			if !ok {
				return nil
			}
			cur = absoluteChild(cur, idx)
			if cur == nil {
				return nil
			}
			continue
		}
		// Named occurrence "type", "type[N]", or "type#N".
		name := part
		occurrence := 0
		if bi := strings.LastIndexAny(part, "[#"); bi >= 0 {
			var digits string
			if part[bi] == '[' {
				if !strings.HasSuffix(part, "]") {
					return nil
				}
				digits = part[bi+1 : len(part)-1]
			} else {
				digits = part[bi+1:]
			}
			n, ok := parseIndex(digits)
			if !ok {
				return nil
			}
			name = part[:bi]
			occurrence = n
		}
		if name == "" || cur == nil {
			return nil
		}
		found := false
		seen := 0
		for ci := 0; ci < cur.ChildCount(); ci++ {
			ch := cur.Child(ci)
			if ch == nil || !ch.IsNamed() || ch.Type(lang) != name {
				continue
			}
			if seen == occurrence {
				cur = ch
				found = true
				break
			}
			seen++
		}
		if !found {
			return nil
		}
	}
	return cur
}
