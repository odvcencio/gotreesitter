//go:build cgo && treesitter_c_parity

package cgoharness

// Direct grammargen-vs-C parity test.
//
// This closes the transitive trust gap: instead of relying on
//   grammargen ≈ ts2go-blob (Go runtime) ≈ C runtime
// we directly compare:
//   grammargen blob (Go runtime) vs C runtime
//
// Run with:
//   GTS_GRAMMARGEN_CGO_ENABLE=1 go test . -tags treesitter_c_parity \
//     -run TestGrammargenCGOParity -v -timeout 30m
//
// Requires /tmp/grammar_parity/ with cloned grammar repos (same as grammargen
// parity tests). Use the Docker runner for OOM-safe execution:
//   cgo_harness/docker/run_grammargen_c_parity.sh --memory 8g

import (
	"context"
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

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/grammars"
)

const (
	grammargenCGOEnableEnv          = "GTS_GRAMMARGEN_CGO_ENABLE"
	grammargenCGORootEnv            = "GTS_GRAMMARGEN_CGO_ROOT"
	grammargenCGOLangsEnv           = "GTS_GRAMMARGEN_CGO_LANGS"
	grammargenCGOMaxCasesEnv        = "GTS_GRAMMARGEN_CGO_MAX_CASES"
	grammargenCGOMaxBytesEnv        = "GTS_GRAMMARGEN_CGO_MAX_BYTES"
	grammargenCGOGenerateTimeoutEnv = "GTS_GRAMMARGEN_CGO_GENERATE_TIMEOUT"
	grammargenCGOFloorsPathEnv      = "GTS_GRAMMARGEN_CGO_FLOORS_PATH"
	grammargenCGORatchetEnv         = "GTS_GRAMMARGEN_CGO_RATCHET_UPDATE"
)

// grammargenCGOMaxWalkFiles bounds corpus directory traversal per directory.
// It is a var so capture-limit regression tests can lower it.
var grammargenCGOMaxWalkFiles = 6000

// grammargenCGOGrammar describes a grammar to test through the
// grammargen → Go runtime → C runtime comparison pipeline.
type grammargenCGOGrammar struct {
	name       string
	grammar    func() *grammargen.Grammar
	jsonPath   string // path to grammar.json (preferred)
	jsPath     string // path to grammar.js (fallback)
	blobFunc   func() *gotreesitter.Language
	genTimeout time.Duration
}

type grammargenCorpusSample struct {
	Text   string
	Path   string
	Source string
}

type grammargenCGODivergence struct {
	Path    string
	Details string
}

func (d grammargenCGODivergence) String() string {
	return fmt.Sprintf("%s: %s", d.Path, d.Details)
}

// grammargenCGOFloorEntry records per-grammar ratchet metrics.
//
// MaxCases records the GTS_GRAMMARGEN_CGO_MAX_CASES value this grammar's
// floor was captured with. TestGrammargenCGOParity reads it back as a
// per-grammar default so a plain, no-env-var run samples the same corpus
// depth the floor expects instead of failing by construction against the
// global default (see grammarMaxCasesFor). An explicit
// GTS_GRAMMARGEN_CGO_MAX_CASES still overrides this per-grammar value.
type grammargenCGOFloorEntry struct {
	Eligible    int `json:"eligible"`
	NoError     int `json:"no_error"`
	TreeParity  int `json:"tree_parity"`
	Divergences int `json:"divergences"`
	MaxCases    int `json:"max_cases,omitempty"`
}

type grammargenCGOFloorFile struct {
	Version      int                                `json:"version"`
	GeneratedAt  string                             `json:"generated_at"`
	CommitSHA    string                             `json:"commit_sha,omitempty"`
	CorpusRoot   string                             `json:"corpus_root"`
	MaxCases     int                                `json:"max_cases"`
	MaxBytes     int                                `json:"max_bytes"`
	GrammarCount int                                `json:"grammar_count"`
	TotalElig    int                                `json:"total_eligible"`
	TotalNoErr   int                                `json:"total_no_error"`
	TotalParity  int                                `json:"total_tree_parity"`
	Metrics      map[string]grammargenCGOFloorEntry `json:"metrics"`
}

// grammargenCGOGrammars lists all grammars that can be imported by grammargen
// and tested against the C reference. Names must match languages.lock entries.
var grammargenCGOGrammars = []grammargenCGOGrammar{
	// ── Languages with C oracle in cgo_harness curated set ──
	{name: "json", jsonPath: "json/src/grammar.json", blobFunc: grammars.JsonLanguage},
	{name: "json5", jsonPath: "json5/src/grammar.json", blobFunc: grammars.Json5Language},
	{name: "css", jsonPath: "css/src/grammar.json", blobFunc: grammars.CssLanguage, genTimeout: 90 * time.Second},
	{name: "html", jsonPath: "html/src/grammar.json", blobFunc: grammars.HtmlLanguage},
	{name: "graphql", jsonPath: "graphql/src/grammar.json", blobFunc: grammars.GraphqlLanguage},
	{name: "toml", jsonPath: "toml/src/grammar.json", blobFunc: grammars.TomlLanguage},
	{name: "yaml", grammar: grammargen.YAMLGrammar, jsonPath: "yaml/src/grammar.json", blobFunc: grammars.YamlLanguage},
	{name: "ini", jsonPath: "ini/src/grammar.json", blobFunc: grammars.IniLanguage},
	{name: "hcl", jsonPath: "hcl/src/grammar.json", blobFunc: grammars.HclLanguage, genTimeout: 60 * time.Second},
	{name: "nix", jsonPath: "nix/src/grammar.json", blobFunc: grammars.NixLanguage},
	{name: "sql", jsonPath: "sql/src/grammar.json", blobFunc: grammars.SqlLanguage, genTimeout: 90 * time.Second},
	{name: "make", jsonPath: "make/src/grammar.json", blobFunc: grammars.MakeLanguage, genTimeout: 60 * time.Second},
	{name: "scala", jsonPath: "scala/src/grammar.json", blobFunc: grammars.ScalaLanguage, genTimeout: 180 * time.Second},
	{name: "gomod", jsonPath: "gomod/src/grammar.json", blobFunc: grammars.GomodLanguage},
	{name: "go", jsonPath: "go/src/grammar.json", blobFunc: grammars.GoLanguage, genTimeout: 45 * time.Second},
	{name: "java", jsonPath: "java/src/grammar.json", blobFunc: grammars.JavaLanguage, genTimeout: 180 * time.Second},
	{name: "python", jsonPath: "python/src/grammar.json", blobFunc: grammars.PythonLanguage, genTimeout: 300 * time.Second},
	{name: "ruby", jsonPath: "ruby/src/grammar.json", blobFunc: grammars.RubyLanguage, genTimeout: 300 * time.Second},
	{name: "crystal", jsonPath: "crystal/src/grammar.json", blobFunc: grammars.CrystalLanguage, genTimeout: 300 * time.Second},
	{name: "javascript", jsonPath: "javascript/src/grammar.json", blobFunc: grammars.JavascriptLanguage, genTimeout: 90 * time.Second},
	{name: "typescript", jsonPath: "typescript/typescript/src/grammar.json", blobFunc: grammars.TypescriptLanguage, genTimeout: 180 * time.Second},
	{name: "tsx", jsonPath: "typescript/tsx/src/grammar.json", blobFunc: grammars.TsxLanguage, genTimeout: 180 * time.Second},
	{name: "c", jsonPath: "c/src/grammar.json", blobFunc: grammars.CLanguage, genTimeout: 60 * time.Second},
	{name: "rust", jsonPath: "rust/src/grammar.json", blobFunc: grammars.RustLanguage, genTimeout: 180 * time.Second},
	// Keep cpp opt-in for direct grammargen-vs-C runs until generation fits the
	// bounded high-value container budget; default ratchets skip seeding it.
	{name: "cpp", jsonPath: "cpp/src/grammar.json", blobFunc: grammars.CppLanguage, genTimeout: 300 * time.Second},
	{name: "cuda", jsonPath: "cuda/src/grammar.json", blobFunc: grammars.CudaLanguage, genTimeout: 300 * time.Second},
	{name: "c_sharp", jsonPath: "c_sharp/src/grammar.json", blobFunc: grammars.CSharpLanguage, genTimeout: 300 * time.Second},
	{name: "cobol", grammar: grammargen.CobolGrammar, jsonPath: "cobol/src/grammar.json", blobFunc: grammars.CobolLanguage, genTimeout: 60 * time.Second},
	// ── Languages without prior C oracle ──
	{name: "csv", jsonPath: "csv/csv/src/grammar.json", blobFunc: grammars.CsvLanguage},
	{name: "diff", jsonPath: "diff/src/grammar.json", blobFunc: grammars.DiffLanguage},
	{name: "gitcommit", jsonPath: "gitcommit_gbprod/src/grammar.json", blobFunc: grammars.GitcommitLanguage},
	{name: "dot", jsonPath: "dot/src/grammar.json", blobFunc: grammars.DotLanguage},
	{name: "ron", jsonPath: "ron/src/grammar.json", blobFunc: grammars.RonLanguage},
	{name: "proto", jsonPath: "proto/src/grammar.json", blobFunc: grammars.ProtoLanguage},
	{name: "comment", jsonPath: "comment/src/grammar.json", blobFunc: grammars.CommentLanguage},
	{name: "pem", jsonPath: "pem/src/grammar.json", blobFunc: grammars.PemLanguage},
	{name: "dockerfile", jsonPath: "dockerfile/src/grammar.json", blobFunc: grammars.DockerfileLanguage},
	{name: "gitattributes", jsonPath: "gitattributes/src/grammar.json", blobFunc: grammars.GitattributesLanguage},
	{name: "jq", jsonPath: "jq/src/grammar.json", blobFunc: grammars.JqLanguage, genTimeout: 60 * time.Second},
	{name: "regex", jsonPath: "regex/src/grammar.json", blobFunc: grammars.RegexLanguage, genTimeout: 90 * time.Second},
	{name: "eds", jsonPath: "eds/src/grammar.json", blobFunc: grammars.EdsLanguage},
	{name: "eex", jsonPath: "eex/src/grammar.json", blobFunc: grammars.EexLanguage},
	{name: "todotxt", jsonPath: "todotxt/src/grammar.json", blobFunc: grammars.TodotxtLanguage},
	{name: "git_rebase", jsonPath: "git_rebase/src/grammar.json", blobFunc: grammars.GitRebaseLanguage},
	{name: "gitignore", jsonPath: "gitignore/src/grammar.json", blobFunc: grammars.GitignoreLanguage},
	{name: "git_config", jsonPath: "git_config/src/grammar.json", blobFunc: grammars.GitConfigLanguage},
	{name: "forth", jsonPath: "forth/src/grammar.json", blobFunc: grammars.ForthLanguage},
	{name: "cpon", jsonPath: "cpon/src/grammar.json", blobFunc: grammars.CponLanguage},
	{name: "scheme", jsonPath: "scheme/src/grammar.json", blobFunc: grammars.SchemeLanguage},
	{name: "textproto", jsonPath: "textproto/src/grammar.json", blobFunc: grammars.TextprotoLanguage},
	{name: "promql", jsonPath: "promql/src/grammar.json", blobFunc: grammars.PromqlLanguage, genTimeout: 60 * time.Second},
	{name: "jsdoc", jsonPath: "jsdoc/src/grammar.json", blobFunc: grammars.JsdocLanguage},
	{name: "properties", jsonPath: "properties/src/grammar.json", blobFunc: grammars.PropertiesLanguage},
	{name: "requirements", jsonPath: "requirements/src/grammar.json", blobFunc: grammars.RequirementsLanguage},
	{name: "ssh_config", jsonPath: "ssh_config/src/grammar.json", blobFunc: grammars.SshConfigLanguage, genTimeout: 45 * time.Second},
	{name: "dart", jsonPath: "dart/src/grammar.json", blobFunc: grammars.DartLanguage, genTimeout: 300 * time.Second},
	{name: "svelte", jsonPath: "svelte/src/grammar.json", blobFunc: grammars.SvelteLanguage, genTimeout: 180 * time.Second},
	{name: "swift", jsonPath: "swift/src/grammar.json", blobFunc: grammars.SwiftLanguage, genTimeout: 120 * time.Second},
	{name: "corn", jsonPath: "corn/src/grammar.json", blobFunc: grammars.CornLanguage},
}

// TestGrammargenCGOParity generates a Language via grammargen, parses
// real-world corpus samples with the Go runtime, then compares node-by-node
// against the C reference parser from languages.lock.
//
// This is the single-hop direct oracle test: grammargen blob vs C runtime.
func TestGrammargenCGOParity(t *testing.T) {
	if !envBool(grammargenCGOEnableEnv, false) {
		t.Skipf("set %s=1 to enable grammargen direct C parity", grammargenCGOEnableEnv)
	}

	// Resolve ratchet mode and floors before any generation. A ratchet
	// update without an explicit target list fails here (2032-1): the
	// default table includes grammars the Docker runner never clones.
	updateRatchet := envBool(grammargenCGORatchetEnv, false)
	langFilter := parseLangFilter(os.Getenv(grammargenCGOLangsEnv))
	if updateRatchet && len(langFilter) == 0 {
		t.Fatalf("%s requires an explicit target list: set %s (for example --langs <lang> via the runner) before generation", grammargenCGORatchetEnv, grammargenCGOLangsEnv)
	}
	floorsPath := strings.TrimSpace(os.Getenv(grammargenCGOFloorsPathEnv))
	if floorsPath == "" {
		floorsPath = defaultGrammargenCGOFloorsPath()
	}
	floors, foundFloors, err := loadGrammargenCGOFloors(floorsPath)
	if err != nil {
		t.Fatalf("load floor file %s: %v", floorsPath, err)
	}
	// Resolve and validate the requested language set before checking the
	// grammar root, so unknown explicit targets fail rather than skip.
	// A default (non-explicit) gate run plans only grammars that have a
	// valid floor entry; grammars without one are logged as skipped, never
	// counted as completed or passing (2032-1, fix 2a).
	selectedGrammars, requestedNames, explicitSelection, skippedNoFloor, err := planGrammargenCGOTargets(langFilter, floors, foundFloors, updateRatchet)
	if err != nil {
		t.Fatalf("explicit grammargen target selection: %v", err)
	}
	if len(skippedNoFloor) > 0 {
		t.Logf("GRAMMARGEN-CGO default selection: skipping grammars without an approved parity floor: %s", strings.Join(skippedNoFloor, ","))
	}

	root := grammargenCGOConfiguredRoot()
	if _, err := os.Stat(root); err != nil {
		if failErr := grammargenCGOExplicitFailure(explicitSelection, fmt.Sprintf("grammar root unavailable: %s", root), err); failErr != nil {
			t.Fatalf("%v", failErr)
		}
		t.Skipf("grammar root unavailable: %s (%v)", root, err)
	}

	maxCasesRaw, maxCasesPresent := os.LookupEnv(grammargenCGOMaxCasesEnv)
	explicitMaxCases, maxCasesExplicit, err := parseGrammargenCGOMaxCases(maxCasesRaw, maxCasesPresent)
	if err != nil {
		t.Fatalf("%s: %v", grammargenCGOMaxCasesEnv, err)
	}
	globalMaxCases := 20
	if maxCasesExplicit {
		globalMaxCases = explicitMaxCases
	}
	maxBytes := envInt(grammargenCGOMaxBytesEnv, 256*1024)
	generateTimeoutOverride, hasGenerateTimeoutOverride, err := grammargenCGOGenerateTimeoutOverride()
	if err != nil {
		t.Fatalf("%s: %v", grammargenCGOGenerateTimeoutEnv, err)
	}

	testedGrammars := 0
	totalElig := 0
	totalNoErr := 0
	totalParity := 0
	observed := map[string]grammargenCGOFloorEntry{}
	completedNames := []string{}
	generationTimeoutFailures := []string{}

	for _, g := range selectedGrammars {
		g := g
		t.Run(g.name, func(t *testing.T) {
			// Sample depth is resolved before expensive generation so an
			// explicit cap below the floor minimum fails fast.
			floorEntry, hasFloor := floors.Metrics[g.name]
			if !foundFloors {
				hasFloor = false
			}
			grammarMaxCases, err := selectGrammargenCGOMaxCases(g.name, maxCasesExplicit, explicitMaxCases, floorEntry, hasFloor)
			if err != nil {
				t.Fatalf("sample depth for %s: %v", g.name, err)
			}

			// Stage 1: Import grammar source from the configured root.
			gram, err := importGrammargenSourceAtRoot(g, root)
			if err != nil {
				if failErr := grammargenCGOExplicitFailure(explicitSelection, "import unavailable", err); failErr != nil {
					t.Fatalf("%v (grammar %s)", failErr, g.name)
				}
				t.Skipf("import unavailable: %v", err)
				return
			}

			// Stage 2: Generate and reload the language blob with timeout.
			timeout := g.genTimeout
			if timeout == 0 {
				timeout = 30 * time.Second
			}
			if hasGenerateTimeoutOverride {
				timeout = generateTimeoutOverride
			}
			genLang, err := grammargenGenerate(gram, timeout)
			if err != nil {
				if explicitSelection && isGrammargenGenerationTimeout(err) {
					generationTimeoutFailures = append(generationTimeoutFailures, g.name)
				}
				if failErr := grammargenCGOExplicitFailure(explicitSelection, "generate failed", err); failErr != nil {
					t.Fatalf("%v (grammar %s)", failErr, g.name)
				}
				t.Skipf("generate failed: %v", err)
				return
			}

			// Adapt external scanner if grammargen produced external symbols.
			refLang := g.blobFunc()
			adaptGrammargenCGOExternalScanner(g.name, refLang, genLang)

			// Stage 3: Load C reference parser.
			cLang, err := ParityCLanguage(g.name)
			if err != nil {
				if skipReason := parityReferenceSkipReason(err); skipReason != "" {
					if failErr := grammargenCGOExplicitFailure(explicitSelection, "skip C reference: "+skipReason, err); failErr != nil {
						t.Fatalf("%v (grammar %s)", failErr, g.name)
					}
					t.Skipf("skip C reference: %s", skipReason)
					return
				}
				t.Fatalf("load C parser: %v", err)
			}
			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				if skipReason := parityReferenceSkipReason(err); skipReason != "" {
					if failErr := grammargenCGOExplicitFailure(explicitSelection, "skip C parser SetLanguage: "+skipReason, err); failErr != nil {
						t.Fatalf("%v (grammar %s)", failErr, g.name)
					}
					t.Skipf("skip C parser SetLanguage: %s", skipReason)
					return
				}
				t.Fatalf("C parser SetLanguage: %v", err)
			}

			// Stage 4: Collect corpus samples.
			candidates := collectGrammargenCorpusSamples(t, g, root, grammarMaxCases*8, maxBytes)
			if g.name == "yaml" {
				candidates = append(collectOwnedYAMLKubernetesCorpusSamples(t, maxBytes), candidates...)
			}
			if len(candidates) == 0 {
				if failErr := grammargenCGOExplicitFailure(explicitSelection, "no corpus samples found", nil); failErr != nil {
					t.Fatalf("%v (grammar %s)", failErr, g.name)
				}
				t.Skip("no corpus samples found")
				return
			}

			genParser := gotreesitter.NewParser(genLang)
			blobParser := gotreesitter.NewParser(refLang)
			metrics := grammargenCGOFloorEntry{MaxCases: grammarMaxCases}
			mismatchLogs := 0

			for i, sample := range candidates {
				if metrics.Eligible >= grammarMaxCases {
					break
				}
				src := []byte(sample.Text)

				// Parse with C reference. A nil tree is an oracle failure,
				// distinct from a valid C tree containing syntax errors.
				cTree := cParser.Parse(src, nil)
				if cTree == nil || cTree.RootNode() == nil {
					if cTree != nil {
						cTree.Close()
					}
					t.Fatalf("C parser returned nil tree for grammar %s sample %d (%s:%s)", g.name, i, sample.Source, sample.Path)
				}
				cRoot := cTree.RootNode()
				if cRoot.HasError() {
					cTree.Close()
					continue
				}
				metrics.Eligible++

				// Parse with grammargen Go runtime.
				genTree, parseErr := genParser.Parse(src)
				if parseErr != nil || genTree == nil || genTree.RootNode() == nil {
					metrics.Divergences++
					if mismatchLogs < 3 {
						mismatchLogs++
						t.Logf("sample %d (%s:%s): grammargen Parse failed: err=%v", i, sample.Source, sample.Path, parseErr)
					}
					cTree.Close()
					if genTree != nil {
						genTree.Release()
					}
					continue
				}
				genRoot := genTree.RootNode()
				if genRoot.HasError() {
					metrics.Divergences++
					if mismatchLogs < 3 {
						mismatchLogs++
						logGrammargenCGOErrorMismatch(t, i, sample, genRoot, genLang, cRoot, refLang)
					}
					cTree.Close()
					genTree.Release()
					continue
				}
				metrics.NoError++

				// Node-by-node structural comparison. TreeParity is credited
				// only for actual generated-versus-C equality; a shared
				// blob divergence is still a direct C divergence.
				var errs []grammargenCGODivergence
				compareGrammargenVsC(genRoot, genLang, cRoot, "root", &errs)

				if len(errs) == 0 {
					parityAdd, divAdd, _ := grammargenCGOClassifyThreeWay(nil, nil, nil)
					metrics.TreeParity += parityAdd
					metrics.Divergences += divAdd
				} else {
					var blobRoot *gotreesitter.Node
					blobTree, blobErr := blobParser.Parse(src)
					if blobErr == nil && blobTree != nil {
						blobRoot = blobTree.RootNode()
					}
					result := classifyGrammargenSample(genRoot, genLang, blobRoot, refLang, cRoot)
					if blobErr != nil {
						result.GenVsBlob = []string{fmt.Sprintf("blob parse failed: %v", blobErr)}
						result.BlobVsC = result.GenVsBlob
					}
					metrics.TreeParity += result.Parity
					metrics.Divergences += result.Divergences
					if mismatchLogs < 3 {
						mismatchLogs++
						if result.Attribution == grammargenCGOAttributionSharedBlobDivergence {
							t.Logf("sample %d (%s:%s): generated matches blob but both diverge from C; counting as direct C divergence\nblob-vs-C divergences:\n%s",
								i, sample.Source, sample.Path, joinTopErrors(result.BlobVsC))
						} else {
							logGrammargenCGOStructuralMismatch(t, i, sample, result.Errs, genRoot, genLang, cRoot, refLang)
						}
					}
					if blobTree != nil {
						blobTree.Release()
					}
				}
				cTree.Close()
				genTree.Release()
			}

			if metrics.Eligible == 0 {
				if failErr := grammargenCGOExplicitFailure(explicitSelection, "no clean C-reference samples in corpus", nil); failErr != nil {
					t.Fatalf("%v (grammar %s)", failErr, g.name)
				}
				t.Skip("no clean C-reference samples in corpus")
				return
			}

			// Ratchet enforcement. In gate mode a floor is mandatory: a
			// missing file or entry is unverified, never a pass.
			if floor, enforce, err := grammargenCGOGateFloor(updateRatchet, floors, foundFloors, g.name); err != nil {
				t.Fatalf("unverified grammargen target %s: %v", g.name, err)
			} else if enforce {
				enforceGrammargenCGORatchet(t, g.name, floor, metrics)
			}

			observed[g.name] = metrics
			totalElig += metrics.Eligible
			totalNoErr += metrics.NoError
			totalParity += metrics.TreeParity
			testedGrammars++
			completedNames = append(completedNames, g.name)

			t.Logf("grammargen-vs-C: eligible=%d no_error=%d tree_parity=%d divergences=%d",
				metrics.Eligible, metrics.NoError, metrics.TreeParity, metrics.Divergences)
		})
	}

	requireComplete := explicitSelection || updateRatchet
	if len(completedNames) == 0 && !requireComplete {
		if len(generationTimeoutFailures) > 0 {
			t.Fatalf("no grammars tested because explicitly requested grammar generation timed out: %s", strings.Join(generationTimeoutFailures, ","))
		}
		t.Skipf("no grammars tested (root=%s)", root)
	}
	if err := validateGrammargenCGOCompletion(requestedNames, completedNames, requireComplete); err != nil {
		t.Fatalf("incomplete grammargen C parity targets: %v (completed: %s)", err, strings.Join(completedNames, ","))
	}
	if len(completedNames) == 0 {
		t.Skipf("no grammars tested (root=%s)", root)
	}
	t.Logf("GRAMMARGEN-CGO COMPLETED: %s", strings.Join(completedNames, ","))

	if updateRatchet {
		if t.Failed() {
			t.Fatalf("refusing to publish grammargen floors after test failure (completed: %s)", strings.Join(completedNames, ","))
		}
		req := grammargenCGOFloorUpdateRequest{
			Path:      floorsPath,
			Existing:  floors,
			Observed:  observed,
			Requested: requestedNames,
			Completed: completedNames,
			Root:      root,
			MaxCases:  globalMaxCases,
			MaxBytes:  maxBytes,
		}
		if err := publishGrammargenCGOFloorUpdate(req); err != nil {
			t.Fatalf("publish grammargen floors: %v", err)
		}
	}

	t.Logf("GRAMMARGEN-CGO SUMMARY: grammars=%d eligible=%d no_error=%d tree_parity=%d",
		testedGrammars, totalElig, totalNoErr, totalParity)
}

func adaptGrammargenCGOExternalScanner(name string, refLang, genLang *gotreesitter.Language) {
	if genLang == nil || len(genLang.ExternalSymbols) == 0 {
		return
	}
	if name != "" && grammars.AdaptScannerForLanguage(name, genLang) {
		return
	}
	if refLang == nil || refLang.ExternalScanner == nil {
		return
	}
	if scanner, ok := gotreesitter.AdaptExternalScannerByExternalOrder(refLang, genLang); ok {
		genLang.ExternalScanner = scanner
	}
}

const (
	grammargenCGOAttributionEqual                = "equal"
	grammargenCGOAttributionSharedBlobDivergence = "shared_blob_divergence"
	grammargenCGOAttributionGeneratedDivergence  = "generated_divergence"
)

// grammargenNodeSnapshot is the observable record compared for a node on
// either side (Go grammargen/blob or C). FieldName is the node's field name
// as a child of its parent ("" for the root).
type grammargenNodeSnapshot struct {
	Type       string
	StartByte  uint32
	EndByte    uint32
	StartPoint gotreesitter.Point
	EndPoint   gotreesitter.Point
	IsNamed    bool
	IsMissing  bool
	IsExtra    bool
	IsError    bool
	HasError   bool
	ChildCount int
	FieldName  string
}

func grammargenGoSnapshot(n *gotreesitter.Node, lang *gotreesitter.Language, fieldName string) grammargenNodeSnapshot {
	if n == nil {
		return grammargenNodeSnapshot{FieldName: fieldName}
	}
	return grammargenNodeSnapshot{
		Type:       n.Type(lang),
		StartByte:  n.StartByte(),
		EndByte:    n.EndByte(),
		StartPoint: n.StartPoint(),
		EndPoint:   n.EndPoint(),
		IsNamed:    n.IsNamed(),
		IsMissing:  n.IsMissing(),
		IsExtra:    n.IsExtra(),
		IsError:    n.IsError(),
		HasError:   n.HasError(),
		ChildCount: n.ChildCount(),
		FieldName:  fieldName,
	}
}

func grammargenCSnapshot(n *sitter.Node, fieldName string) grammargenNodeSnapshot {
	if n == nil {
		return grammargenNodeSnapshot{FieldName: fieldName}
	}
	sp := n.StartPosition()
	ep := n.EndPosition()
	return grammargenNodeSnapshot{
		Type:       n.Kind(),
		StartByte:  uint32(n.StartByte()),
		EndByte:    uint32(n.EndByte()),
		StartPoint: gotreesitter.Point{Row: uint32(sp.Row), Column: uint32(sp.Column)},
		EndPoint:   gotreesitter.Point{Row: uint32(ep.Row), Column: uint32(ep.Column)},
		IsNamed:    n.IsNamed(),
		IsMissing:  n.IsMissing(),
		IsExtra:    n.IsExtra(),
		IsError:    n.IsError(),
		HasError:   n.HasError(),
		ChildCount: int(n.ChildCount()),
		FieldName:  fieldName,
	}
}

// grammargenSnapshotDifferences compares two observable node records property
// by property. It is the shared core of the Go-versus-C and Go-versus-Go
// grammargen comparators.
func grammargenSnapshotDifferences(left, right grammargenNodeSnapshot, path string) []grammargenCGODivergence {
	var errs []grammargenCGODivergence
	add := func(details string) {
		errs = append(errs, grammargenCGODivergence{Path: path, Details: details})
	}
	if left.Type != right.Type {
		add(fmt.Sprintf("Type left=%q right=%q", left.Type, right.Type))
	}
	if left.FieldName != right.FieldName {
		add(fmt.Sprintf("FieldName left=%q right=%q", left.FieldName, right.FieldName))
	}
	if left.StartByte != right.StartByte {
		add(fmt.Sprintf("StartByte left=%d right=%d", left.StartByte, right.StartByte))
	}
	if left.EndByte != right.EndByte {
		add(fmt.Sprintf("EndByte left=%d right=%d", left.EndByte, right.EndByte))
	}
	if left.StartPoint != right.StartPoint {
		add(fmt.Sprintf("StartPoint left=%v right=%v", left.StartPoint, right.StartPoint))
	}
	if left.EndPoint != right.EndPoint {
		add(fmt.Sprintf("EndPoint left=%v right=%v", left.EndPoint, right.EndPoint))
	}
	if left.IsNamed != right.IsNamed {
		add(fmt.Sprintf("IsNamed left=%v right=%v", left.IsNamed, right.IsNamed))
	}
	if left.IsMissing != right.IsMissing {
		add(fmt.Sprintf("IsMissing left=%v right=%v", left.IsMissing, right.IsMissing))
	}
	if left.IsExtra != right.IsExtra {
		add(fmt.Sprintf("IsExtra left=%v right=%v", left.IsExtra, right.IsExtra))
	}
	if left.IsError != right.IsError {
		add(fmt.Sprintf("IsError left=%v right=%v", left.IsError, right.IsError))
	}
	if left.HasError != right.HasError {
		add(fmt.Sprintf("HasError left=%v right=%v", left.HasError, right.HasError))
	}
	if left.ChildCount != right.ChildCount {
		add(fmt.Sprintf("ChildCount left=%d right=%d", left.ChildCount, right.ChildCount))
	}
	return errs
}

func grammargenDivergenceStrings(errs []grammargenCGODivergence) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.String())
	}
	return out
}

// grammargenCGOClassifyThreeWay credits parity only when the generated tree
// actually equals C. A generated tree that matches the shipped blob while
// both diverge from C is a shared divergence: still counted as a direct
// divergence, with its attribution reported separately.
func grammargenCGOClassifyThreeWay(genVsC, genVsBlob, blobVsC []string) (parity int, divergences int, attribution string) {
	if len(genVsC) == 0 {
		return 1, 0, grammargenCGOAttributionEqual
	}
	if len(genVsBlob) == 0 && len(blobVsC) > 0 {
		return 0, len(genVsC), grammargenCGOAttributionSharedBlobDivergence
	}
	return 0, len(genVsC), grammargenCGOAttributionGeneratedDivergence
}

// grammargenCGOBlobVsCStrings is the production blob-vs-C comparison: the
// same snapshot-based Go-versus-C comparator used for generated-vs-C, so
// point/IsExtra/IsError-only differences shared by generated and blob are
// attributed as shared rather than generated-specific (FINDING-004).
func grammargenCGOBlobVsCStrings(blobRoot *gotreesitter.Node, blobLang *gotreesitter.Language, cRoot *sitter.Node) []string {
	var errs []grammargenCGODivergence
	compareGrammargenVsC(blobRoot, blobLang, cRoot, "root", &errs)
	return grammargenDivergenceStrings(errs)
}

// grammargenCGOSampleClassification is the result of the per-sample
// three-way comparison TestGrammargenCGOParity performs in production.
type grammargenCGOSampleClassification struct {
	Errs        []grammargenCGODivergence
	GenVsC      []string
	GenVsBlob   []string
	BlobVsC     []string
	Parity      int
	Divergences int
	Attribution string
}

// classifyGrammargenSample is the production per-sample three-way
// comparison (2032-2): generated-vs-C, generated-vs-blob, and blob-vs-C via
// grammargenCGOBlobVsCStrings, classified by grammargenCGOClassifyThreeWay.
// blobRoot may be nil when the blob parse was unavailable.
func classifyGrammargenSample(genRoot *gotreesitter.Node, genLang *gotreesitter.Language, blobRoot *gotreesitter.Node, refLang *gotreesitter.Language, cRoot *sitter.Node) grammargenCGOSampleClassification {
	var errs []grammargenCGODivergence
	compareGrammargenVsC(genRoot, genLang, cRoot, "root", &errs)
	if len(errs) == 0 {
		parity, div, attribution := grammargenCGOClassifyThreeWay(nil, nil, nil)
		return grammargenCGOSampleClassification{Errs: errs, Parity: parity, Divergences: div, Attribution: attribution}
	}
	genVsC := grammargenDivergenceStrings(errs)
	genVsBlob := []string{"blob comparison unavailable"}
	blobVsC := []string{"blob comparison unavailable"}
	if blobRoot != nil && !blobRoot.HasError() {
		var genVsBlobErrs []string
		compareGoTreesForLangs(genRoot, genLang, blobRoot, refLang, "root", &genVsBlobErrs)
		genVsBlob = genVsBlobErrs
		blobVsC = grammargenCGOBlobVsCStrings(blobRoot, refLang, cRoot)
	} else if blobRoot != nil {
		genVsBlob = []string{"blob root unavailable or has error"}
		blobVsC = genVsBlob
	}
	parity, div, attribution := grammargenCGOClassifyThreeWay(genVsC, genVsBlob, blobVsC)
	return grammargenCGOSampleClassification{
		Errs: errs, GenVsC: genVsC, GenVsBlob: genVsBlob, BlobVsC: blobVsC,
		Parity: parity, Divergences: div, Attribution: attribution,
	}
}

// compareGrammargenVsC walks a grammargen Go tree and a C sitter tree in
// lockstep, recording structural divergences.
func compareGrammargenVsC(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node, path string, errs *[]grammargenCGODivergence) {
	compareGrammargenVsCFields(goNode, goLang, cNode, path, "", "", errs)
}

func compareGrammargenVsCFields(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node, path, goField, cField string, errs *[]grammargenCGODivergence) {
	if len(*errs) >= 20 {
		return
	}
	if goNode == nil || cNode == nil {
		if goNode != nil || cNode != nil {
			*errs = append(*errs, grammargenCGODivergence{Path: path, Details: "nil mismatch"})
		}
		return
	}
	goSnap := grammargenGoSnapshot(goNode, goLang, goField)
	cSnap := grammargenCSnapshot(cNode, cField)
	*errs = append(*errs, grammargenSnapshotDifferences(goSnap, cSnap, path)...)
	if goSnap.Type != cSnap.Type || goSnap.ChildCount != cSnap.ChildCount {
		return
	}
	for i := 0; i < goSnap.ChildCount; i++ {
		childPath := fmt.Sprintf("%s[%d]", path, i)
		goChild := goNode.Child(i)
		cChild := cNode.Child(uint(i))
		if goChild == nil || cChild == nil {
			if goChild != nil || cChild != nil {
				*errs = append(*errs, grammargenCGODivergence{Path: childPath, Details: "nil mismatch"})
			}
			continue
		}
		compareGrammargenVsCFields(goChild, goLang, cChild, childPath, goNode.FieldNameForChild(i, goLang), cNode.FieldNameForChild(uint32(i)), errs)
	}
}

func logGrammargenCGOErrorMismatch(t *testing.T, sampleIndex int, sample grammargenCorpusSample, genRoot *gotreesitter.Node, genLang *gotreesitter.Language, cRoot *sitter.Node, refLang *gotreesitter.Language) {
	t.Helper()
	t.Logf("sample %d (%s:%s): grammargen has ERROR, C is clean\nsource:\n%s\nGEN root: %s\nGEN first ERROR: %s\nBLOB root: %s\nC root: %s",
		sampleIndex,
		sample.Source,
		sample.Path,
		clipLogText(sample.Text, 1200),
		describeGoNode(genRoot, genLang, sample.Text),
		describeFirstGoError(genRoot, genLang, sample.Text),
		describeBlobRoot(sample.Text, refLang),
		describeCNode(cRoot, sample.Text),
	)
}

func logGrammargenCGOStructuralMismatch(t *testing.T, sampleIndex int, sample grammargenCorpusSample, errs []grammargenCGODivergence, genRoot *gotreesitter.Node, genLang *gotreesitter.Language, cRoot *sitter.Node, refLang *gotreesitter.Language) {
	t.Helper()
	shown := errs
	if len(shown) > 5 {
		shown = shown[:5]
	}
	parts := make([]string, 0, len(shown))
	for _, err := range shown {
		parts = append(parts, err.String())
	}
	first := errs[0]
	genNode := findGoNodeByComparePath(genRoot, first.Path)
	cNode := findCNodeByComparePath(cRoot, first.Path)
	t.Logf("sample %d (%s:%s): %d divergence(s): %s\nsource:\n%s\nGEN root: %s\nGEN node: %s\nC node: %s\nBLOB root: %s",
		sampleIndex,
		sample.Source,
		sample.Path,
		len(errs),
		strings.Join(parts, "; "),
		clipLogText(sample.Text, 1200),
		describeGoNode(genRoot, genLang, sample.Text),
		describeGoNode(genNode, genLang, sample.Text),
		describeCNode(cNode, sample.Text),
		describeBlobRoot(sample.Text, refLang),
	)
}

func describeFirstGoError(root *gotreesitter.Node, lang *gotreesitter.Language, src string) string {
	if root == nil {
		return "<nil>"
	}
	if !root.HasError() {
		return "<none>"
	}
	node := firstGoErrorNode(root)
	if node == nil {
		return "<missing error node>"
	}
	return describeGoNode(node, lang, src)
}

func firstGoErrorNode(node *gotreesitter.Node) *gotreesitter.Node {
	if node == nil {
		return nil
	}
	if node.IsError() {
		return node
	}
	for i := 0; i < node.ChildCount(); i++ {
		if got := firstGoErrorNode(node.Child(i)); got != nil {
			return got
		}
	}
	return nil
}

func describeBlobRoot(src string, refLang *gotreesitter.Language) string {
	if refLang == nil {
		return "<nil>"
	}
	tree, err := gotreesitter.NewParser(refLang).Parse([]byte(src))
	if err != nil {
		return fmt.Sprintf("<blob parse error: %v>", err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		return "<blob nil root>"
	}
	return describeGoNode(root, refLang, src)
}

func describeGoNode(node *gotreesitter.Node, lang *gotreesitter.Language, src string) string {
	if node == nil {
		return "<nil>"
	}
	sexpr := ""
	if node.EndByte()-node.StartByte() <= 256 && node.ChildCount() <= 16 {
		sexpr = clipLogText(node.SExpr(lang), 400)
	}
	if sexpr == "" {
		return fmt.Sprintf("type=%q range=[%d:%d] named=%v children=%d snippet=%q",
			node.Type(lang),
			node.StartByte(),
			node.EndByte(),
			node.IsNamed(),
			node.ChildCount(),
			nodeSnippet(src, int(node.StartByte()), int(node.EndByte()), 160),
		)
	}
	return fmt.Sprintf("type=%q range=[%d:%d] named=%v children=%d snippet=%q sexpr=%s",
		node.Type(lang),
		node.StartByte(),
		node.EndByte(),
		node.IsNamed(),
		node.ChildCount(),
		nodeSnippet(src, int(node.StartByte()), int(node.EndByte()), 160),
		sexpr,
	)
}

func describeCNode(node *sitter.Node, src string) string {
	if node == nil {
		return "<nil>"
	}
	return fmt.Sprintf("type=%q range=[%d:%d] named=%v children=%d snippet=%q",
		node.Kind(),
		node.StartByte(),
		node.EndByte(),
		node.IsNamed(),
		node.ChildCount(),
		nodeSnippet(src, int(node.StartByte()), int(node.EndByte()), 160),
	)
}

func nodeSnippet(src string, start, end, maxLen int) string {
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	if end > len(src) {
		end = len(src)
	}
	if start > len(src) {
		start = len(src)
	}
	snippet := strings.ReplaceAll(src[start:end], "\n", "\\n")
	return clipLogText(snippet, maxLen)
}

func clipLogText(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

func findGoNodeByComparePath(root *gotreesitter.Node, path string) *gotreesitter.Node {
	if root == nil || path == "" || path == "root" {
		return root
	}
	node := root
	for _, idx := range parseComparePath(path) {
		if node == nil || idx < 0 || idx >= node.ChildCount() {
			return nil
		}
		node = node.Child(idx)
	}
	return node
}

func findCNodeByComparePath(root *sitter.Node, path string) *sitter.Node {
	if root == nil || path == "" || path == "root" {
		return root
	}
	node := root
	for _, idx := range parseComparePath(path) {
		if node == nil || idx < 0 || idx >= int(node.ChildCount()) {
			return nil
		}
		node = node.Child(uint(idx))
	}
	return node
}

func parseComparePath(path string) []int {
	var out []int
	for len(path) > 0 {
		open := strings.IndexByte(path, '[')
		if open < 0 {
			break
		}
		close := strings.IndexByte(path[open:], ']')
		if close < 0 {
			break
		}
		idx, err := strconv.Atoi(path[open+1 : open+close])
		if err == nil {
			out = append(out, idx)
		}
		path = path[open+close+1:]
	}
	return out
}

const defaultGrammargenCGORoot = "/tmp/grammar_parity"

// grammargenCGOConfiguredRoot resolves the grammar root once for both import
// and corpus discovery. GTS_GRAMMARGEN_CGO_ROOT wins, then the shared parity
// repo root, then the historical default.
func grammargenCGOConfiguredRoot() string {
	if root := strings.TrimSpace(os.Getenv(grammargenCGORootEnv)); root != "" {
		return root
	}
	if root := strings.TrimSpace(os.Getenv("GTS_PARITY_REPO_ROOT")); root != "" {
		return root
	}
	return defaultGrammargenCGORoot
}

// resolveGrammargenPath joins a root-relative grammar path under root,
// rejecting absolute and escaping paths.
func resolveGrammargenPath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("grammar path is empty")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("grammar path %q is absolute, want path relative to root %q", rel, root)
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("grammar path %q escapes root %q", rel, root)
	}
	rootClean := filepath.Clean(root)
	joined := filepath.Join(rootClean, clean)
	back, err := filepath.Rel(rootClean, joined)
	if err != nil {
		return "", fmt.Errorf("grammar path %q relative to root %q: %w", rel, root, err)
	}
	if back == ".." || strings.HasPrefix(back, "../") || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("grammar path %q escapes root %q", rel, root)
	}
	return joined, nil
}

// grammargenGrammarFilePath resolves a grammar table entry against root.
// Relative (table) paths go through resolveGrammargenPath. Absolute paths
// from direct test callers (a concrete repo dir) are accepted only when they
// stay inside the selected root, so an alternate root never falls back to a
// stale default checkout.
func grammargenGrammarFilePath(g grammargenCGOGrammar, root string) (string, bool, error) {
	raw := g.jsonPath
	isJSON := true
	if raw == "" {
		raw = g.jsPath
		isJSON = false
	}
	if raw == "" {
		return "", false, fmt.Errorf("grammar %s has no jsonPath or jsPath", g.name)
	}
	if filepath.IsAbs(raw) {
		rootClean := filepath.Clean(root)
		clean := filepath.Clean(raw)
		back, err := filepath.Rel(rootClean, clean)
		if err != nil {
			return "", false, fmt.Errorf("grammar path %q relative to root %q: %w", raw, root, err)
		}
		if back == "." || back == ".." || strings.HasPrefix(back, "../") || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
			return "", false, fmt.Errorf("absolute grammar path %q is outside configured root %q", raw, root)
		}
		return clean, isJSON, nil
	}
	resolved, err := resolveGrammargenPath(root, raw)
	if err != nil {
		return "", false, err
	}
	return resolved, isJSON, nil
}

// importGrammargenSourceFile reads a grammar file a caller has already
// resolved and verified (for example a locked-C test that pinned its repo
// dir) directly, with no configured-root check (2032-3). The kind is
// inferred from the .json/.js suffix.
func importGrammargenSourceFile(path string) (*grammargen.Grammar, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read grammar %s: %w", path, err)
	}
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".json"):
		return grammargen.ImportGrammarJSON(data)
	case strings.HasSuffix(lower, ".js"):
		return grammargen.ImportGrammarJS(data)
	default:
		return nil, fmt.Errorf("grammar path %q has no .json or .js suffix", path)
	}
}

// importLockedParityRepoGrammar is the FU-040 path shared by locked-C
// callers: a verified concrete repo dir is read directly and the
// configured root is deliberately not consulted or joined again.
func importLockedParityRepoGrammar(entry parityLockEntry) (*grammargen.Grammar, bool, error) {
	repoDir, ok := parityLocalRepoDir(entry)
	if !ok {
		return nil, false, nil
	}
	if err := verifyPinnedRepo(repoDir, entry.Commit); err != nil {
		return nil, true, err
	}
	grammar, err := importGrammargenSourceFile(filepath.Join(repoDir, "src", "grammar.json"))
	if err != nil {
		return nil, true, err
	}
	return grammar, true, nil
}

// importGrammargenSource imports a root-relative table entry under the
// configured root. Callers holding an already-resolved concrete path
// (for example a locked-C test that verified its repo dir, possibly under
// a relative GTS_PARITY_REPO_ROOT) must call importGrammargenSourceFile
// directly instead, so the configured root is not joined a second time
// (FU-040).
func importGrammargenSource(g grammargenCGOGrammar) (*grammargen.Grammar, error) {
	return importGrammargenSourceAtRoot(g, grammargenCGOConfiguredRoot())
}

func importGrammargenSourceAtRoot(g grammargenCGOGrammar, root string) (*grammargen.Grammar, error) {
	if g.grammar != nil {
		return g.grammar(), nil
	}
	path, isJSON, err := grammargenGrammarFilePath(g, root)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read grammar %s: %w", path, err)
	}
	if isJSON {
		return grammargen.ImportGrammarJSON(data)
	}
	return grammargen.ImportGrammarJS(data)
}

func grammargenGenerate(gram *grammargen.Grammar, timeout time.Duration) (*gotreesitter.Language, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	_, blob, err := grammargen.GenerateLanguageAndBlobWithContext(ctx, gram)
	if err != nil && ctx.Err() != nil {
		return nil, grammargenGenerationTimeoutError{timeout: timeout}
	}
	if err != nil {
		return nil, err
	}
	// LoadLanguage records the exact generated bytes. Scanner adaptation then
	// binds checkpoint identity to this generated grammar, not to the reference.
	lang, err := gotreesitter.LoadLanguage(blob)
	if err != nil {
		return nil, fmt.Errorf("load generated language blob: %w", err)
	}
	return lang, nil
}

type grammargenGenerationTimeoutError struct {
	timeout time.Duration
}

func (e grammargenGenerationTimeoutError) Error() string {
	return fmt.Sprintf("generation timed out after %v", e.timeout)
}

func isGrammargenGenerationTimeout(err error) bool {
	var timeoutErr grammargenGenerationTimeoutError
	return errors.As(err, &timeoutErr)
}

// grammargenCorpusDeps are the filesystem operations corpus discovery
// depends on, injectable so partial-input failures can be exercised.
type grammargenCorpusDeps struct {
	readFile    func(string) ([]byte, error)
	walkFiles   func(string) ([]string, error)
	listSubdirs func(string, []string) ([]string, error)
}

func defaultGrammargenCorpusDeps() grammargenCorpusDeps {
	return grammargenCorpusDeps{
		readFile:    os.ReadFile,
		walkFiles:   walkFiles,
		listSubdirs: existingSubdirs,
	}
}

func (d grammargenCorpusDeps) withDefaults() grammargenCorpusDeps {
	def := defaultGrammargenCorpusDeps()
	if d.readFile == nil {
		d.readFile = def.readFile
	}
	if d.walkFiles == nil {
		d.walkFiles = def.walkFiles
	}
	if d.listSubdirs == nil {
		d.listSubdirs = def.listSubdirs
	}
	return d
}

// collectGrammargenCorpusSamples gathers test inputs from the grammar's
// repository: tree-sitter corpus blocks, highlight fixtures, raw examples.
// Any unexpected discovery or read failure fails the calling subtest rather
// than silently changing the measured sample population.
func collectGrammargenCorpusSamples(t *testing.T, g grammargenCGOGrammar, root string, limit, maxBytes int) []grammargenCorpusSample {
	t.Helper()
	samples, err := collectGrammargenCorpusSamplesWithDeps(g, root, limit, maxBytes, defaultGrammargenCorpusDeps())
	if err != nil {
		t.Fatalf("collect grammargen corpus for %s: %v", g.name, err)
	}
	return samples
}

func collectGrammargenCorpusSamplesWithDeps(g grammargenCGOGrammar, root string, limit, maxBytes int, deps grammargenCorpusDeps) ([]grammargenCorpusSample, error) {
	deps = deps.withDefaults()
	repoRoot, err := grammargenRepoRoot(g, root)
	if err != nil {
		return nil, err
	}
	if repoRoot == "" {
		return nil, nil
	}

	corpusDirs, err := deps.listSubdirs(repoRoot, []string{
		"test/corpus", "tests/corpus", "corpus",
	})
	if err != nil {
		return nil, fmt.Errorf("list corpus dirs under %s: %w", repoRoot, err)
	}
	sampleDirs, err := deps.listSubdirs(repoRoot, []string{
		"examples", "example", "samples", "fixtures",
		"test/highlight", "tests/highlight",
		"test/highlights", "tests/highlights",
		"test/fixtures", "tests/fixtures",
	})
	if err != nil {
		return nil, fmt.Errorf("list sample dirs under %s: %w", repoRoot, err)
	}

	seen := map[string]struct{}{}
	var out []grammargenCorpusSample

	// Corpus blocks first (highest signal).
	for _, dir := range corpusDirs {
		paths, err := deps.walkFiles(dir)
		if err != nil {
			return nil, fmt.Errorf("walk corpus dir %s: %w", dir, err)
		}
		for _, path := range paths {
			data, err := deps.readFile(path)
			if err != nil {
				return nil, fmt.Errorf("read corpus file %s: %w", path, err)
			}
			blocks := extractCorpusBlocks(data)
			if len(blocks) > 0 {
				for _, block := range blocks {
					if s, ok := cleanSample(block, maxBytes, seen); ok {
						out = append(out, grammargenCorpusSample{Text: s, Path: path, Source: "corpus_block"})
					}
				}
			} else if s, ok := cleanSample(string(data), maxBytes, seen); ok {
				out = append(out, grammargenCorpusSample{Text: s, Path: path, Source: "corpus_raw"})
			}
		}
	}

	// Raw sample files.
	for _, dir := range sampleDirs {
		paths, err := deps.walkFiles(dir)
		if err != nil {
			return nil, fmt.Errorf("walk sample dir %s: %w", dir, err)
		}
		for _, path := range paths {
			data, err := deps.readFile(path)
			if err != nil {
				return nil, fmt.Errorf("read sample file %s: %w", path, err)
			}
			if s, ok := cleanSample(string(data), maxBytes, seen); ok {
				out = append(out, grammargenCorpusSample{Text: s, Path: path, Source: "repo_raw"})
			}
		}
	}

	// Sort: smaller first for fast feedback.
	sort.Slice(out, func(i, j int) bool { return len(out[i].Text) < len(out[j].Text) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func collectOwnedYAMLKubernetesCorpusSamples(t *testing.T, maxBytes int) []grammargenCorpusSample {
	t.Helper()
	root := filepath.Join("..", "grammargen", "testdata", "yaml", "kubernetes")
	paths := []string{
		"csi-hostpath-testing.yaml",
		"etcd-statefulset.yaml",
	}
	seen := map[string]struct{}{}
	out := make([]grammargenCorpusSample, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatalf("read owned YAML Kubernetes fixture %s: %v", path, err)
		}
		sample, ok := cleanSample(string(data), maxBytes, seen)
		if !ok {
			t.Fatalf("invalid owned YAML Kubernetes fixture %s", path)
		}
		out = append(out, grammargenCorpusSample{
			Text:   sample,
			Path:   filepath.Join(root, path),
			Source: "owned_kubernetes",
		})
	}
	return out
}

func grammargenRepoRoot(g grammargenCGOGrammar, root string) (string, error) {
	for _, raw := range []string{g.jsonPath, g.jsPath} {
		if raw == "" {
			continue
		}
		var relSlash string
		if filepath.IsAbs(raw) {
			back, err := filepath.Rel(filepath.Clean(root), filepath.Clean(raw))
			if err != nil {
				return "", fmt.Errorf("grammar path %q relative to root %q: %w", raw, root, err)
			}
			relSlash = filepath.ToSlash(back)
		} else {
			joined, err := resolveGrammargenPath(root, raw)
			if err != nil {
				return "", err
			}
			back, err := filepath.Rel(filepath.Clean(root), joined)
			if err != nil {
				return "", fmt.Errorf("grammar path %q relative to root %q: %w", raw, root, err)
			}
			relSlash = filepath.ToSlash(back)
		}
		if relSlash == ".." || strings.HasPrefix(relSlash, "../") {
			return "", fmt.Errorf("grammar path %q escapes root %q", raw, root)
		}
		parts := strings.Split(relSlash, "/")
		if len(parts) == 0 || parts[0] == "." || parts[0] == "" || parts[0] == ".." {
			continue
		}
		repoRoot := filepath.Join(root, parts[0])
		info, statErr := os.Stat(repoRoot)
		if statErr == nil && info.IsDir() {
			return repoRoot, nil
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			return "", fmt.Errorf("stat repo root %s: %w", repoRoot, statErr)
		}
	}
	return "", nil
}

// existingSubdirs returns the conventional subdirectories that exist under
// root. A nonexistent optional directory is absent; any other stat failure
// (or a non-directory at a conventional path) is an error with path context.
func existingSubdirs(root string, subs []string) ([]string, error) {
	var out []string
	for _, sub := range subs {
		dir := filepath.Join(root, sub)
		info, err := os.Stat(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("stat corpus dir %s: %w", dir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("corpus path %s is not a directory", dir)
		}
		out = append(out, dir)
	}
	return out, nil
}

// walkFiles lists files under dir in deterministic order. Intentional
// exclusions (VCS/vendor dirs) and the grammargenCGOMaxWalkFiles cap are
// bounded completion; traversal errors propagate with path context.
func walkFiles(dir string) ([]string, error) {
	var out []string
	scanned := 0
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk %s: %w", path, err)
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "target" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		scanned++
		if scanned > grammargenCGOMaxWalkFiles {
			return fs.SkipAll
		}
		out = append(out, path)
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

func cleanSample(text string, maxBytes int, seen map[string]struct{}) (string, bool) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" || len(trimmed) > maxBytes || !utf8.ValidString(normalized) || strings.ContainsRune(normalized, '\x00') {
		return "", false
	}
	if _, ok := seen[trimmed]; ok {
		return "", false
	}
	seen[trimmed] = struct{}{}
	return normalized, true
}

func extractCorpusBlocks(data []byte) []string {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var out []string
	for i := 0; i < len(lines); {
		if !isEqualsFence(lines[i]) {
			i++
			continue
		}
		i++
		for i < len(lines) && !isEqualsFence(lines[i]) {
			i++
		}
		if i >= len(lines) {
			break
		}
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

func enforceGrammargenCGORatchet(t *testing.T, name string, floor, cur grammargenCGOFloorEntry) {
	t.Helper()
	for _, msg := range grammargenCGORatchetRegressions(name, floor, cur) {
		t.Error(msg)
	}
}

func grammargenCGORatchetRegressions(name string, floor, cur grammargenCGOFloorEntry) []string {
	var out []string
	if cur.Eligible < floor.Eligible {
		out = append(out, fmt.Sprintf("ratchet regression [%s] eligible: %d < floor %d", name, cur.Eligible, floor.Eligible))
	}
	if cur.NoError < floor.NoError {
		out = append(out, fmt.Sprintf("ratchet regression [%s] no_error: %d < floor %d", name, cur.NoError, floor.NoError))
	}
	if cur.TreeParity < floor.TreeParity {
		out = append(out, fmt.Sprintf("ratchet regression [%s] tree_parity: %d < floor %d", name, cur.TreeParity, floor.TreeParity))
	}
	if cur.Divergences > floor.Divergences {
		out = append(out, fmt.Sprintf("ratchet regression [%s] divergences: %d > floor %d", name, cur.Divergences, floor.Divergences))
	}
	return out
}

// selectGrammargenCGOTargets validates an explicit language filter against
// the known grammar table. Unknown names are an error, never a silent skip.
func selectGrammargenCGOTargets(filter map[string]bool) ([]grammargenCGOGrammar, []string, bool, error) {
	if len(filter) == 0 {
		selected := make([]grammargenCGOGrammar, len(grammargenCGOGrammars))
		copy(selected, grammargenCGOGrammars)
		requested := make([]string, 0, len(selected))
		for _, g := range selected {
			requested = append(requested, g.name)
		}
		return selected, requested, false, nil
	}
	known := map[string]bool{}
	for _, g := range grammargenCGOGrammars {
		known[g.name] = true
	}
	var unknown []string
	for name := range filter {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, nil, true, fmt.Errorf("unknown grammargen C parity target(s): %s", strings.Join(unknown, ","))
	}
	var selected []grammargenCGOGrammar
	var requested []string
	for _, g := range grammargenCGOGrammars {
		if filter[g.name] {
			selected = append(selected, g)
			requested = append(requested, g.name)
		}
	}
	return selected, requested, true, nil
}

// planGrammargenCGOTargets resolves the grammars TestGrammargenCGOParity
// will run. Explicit selections are kept whole (a missing floor then fails
// in gate mode). A default gate run plans only grammars with a valid floor
// entry and reports the rest as skippedNoFloor: they are never completed or
// passing (2032-1). A present but invalid floor entry is an error naming
// the entry, not a skip (FU-041). A ratchet update without an explicit
// list is an error before any generation.
func planGrammargenCGOTargets(filter map[string]bool, floors grammargenCGOFloorFile, foundFloors bool, updateRatchet bool) ([]grammargenCGOGrammar, []string, bool, []string, error) {
	selected, requested, explicit, err := selectGrammargenCGOTargets(filter)
	if err != nil {
		return nil, nil, explicit, nil, err
	}
	if updateRatchet && !explicit {
		return nil, nil, explicit, nil, fmt.Errorf("%s requires an explicit target list: set %s (for example --langs <lang> via the runner) before generation", grammargenCGORatchetEnv, grammargenCGOLangsEnv)
	}
	if explicit || updateRatchet {
		return selected, requested, explicit, nil, nil
	}
	var planned []grammargenCGOGrammar
	var plannedNames []string
	var skipped []string
	for _, g := range selected {
		entry, ok := floors.Metrics[g.name]
		if !ok {
			skipped = append(skipped, g.name)
			continue
		}
		if err := validateGrammargenCGOFloorEntry(g.name, entry); err != nil {
			return nil, nil, false, nil, err
		}
		planned = append(planned, g)
		plannedNames = append(plannedNames, g.name)
	}
	return planned, plannedNames, false, skipped, nil
}

// validateGrammagenCGOCompletion rejects duplicate or unrequested
// completions always, and missing requested completions when required.
func validateGrammargenCGOCompletion(requested, completed []string, requireComplete bool) error {
	reqSet := map[string]bool{}
	for _, name := range requested {
		if reqSet[name] {
			return fmt.Errorf("duplicate requested target %q", name)
		}
		reqSet[name] = true
	}
	doneSet := map[string]bool{}
	for _, name := range completed {
		if doneSet[name] {
			return fmt.Errorf("duplicate completed target %q", name)
		}
		doneSet[name] = true
		if !reqSet[name] {
			return fmt.Errorf("completed target %q was not requested", name)
		}
	}
	if requireComplete {
		var missing []string
		for _, name := range requested {
			if !doneSet[name] {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("requested target(s) did not complete: %s", strings.Join(missing, ","))
		}
	}
	return nil
}

// grammargenCGOExplicitFailure turns a stage failure into an error for an
// explicitly requested target; for a default run it returns nil (skip).
func grammargenCGOExplicitFailure(explicit bool, stage string, err error) error {
	if !explicit {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return fmt.Errorf("%s", stage)
}

func parseGrammargenCGOMaxCases(raw string, present bool) (int, bool, error) {
	if !present {
		return 0, false, nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true, fmt.Errorf("must be a positive integer when set")
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, true, fmt.Errorf("invalid integer %q: %w", trimmed, err)
	}
	if n <= 0 {
		return 0, true, fmt.Errorf("must be positive, got %d", n)
	}
	return n, true, nil
}

// selectGrammargenCGOMaxCases resolves how many corpus samples a grammar is
// measured on: an explicit cap wins (but must reach the floor minimum), else
// the floor-pinned MaxCases, else the ordinary default of 20.
func selectGrammargenCGOMaxCases(name string, explicit bool, explicitValue int, floor grammargenCGOFloorEntry, hasFloor bool) (int, error) {
	if explicit {
		if explicitValue <= 0 {
			return 0, fmt.Errorf("explicit max cases for %s must be positive, got %d", name, explicitValue)
		}
		if hasFloor {
			if err := validateGrammargenCGOFloorEntry(name, floor); err != nil {
				return 0, err
			}
			if explicitValue < floor.Eligible {
				return 0, fmt.Errorf("explicit max cases %d for %s is below its floor eligible minimum %d", explicitValue, name, floor.Eligible)
			}
		}
		return explicitValue, nil
	}
	if hasFloor {
		if err := validateGrammargenCGOFloorEntry(name, floor); err != nil {
			return 0, err
		}
		if floor.MaxCases > 0 {
			return floor.MaxCases, nil
		}
	}
	return 20, nil
}

func validateGrammargenCGOFloorEntry(name string, e grammargenCGOFloorEntry) error {
	if e.Eligible <= 0 {
		return fmt.Errorf("invalid parity floor for %q: eligible must be positive, got %d", name, e.Eligible)
	}
	if e.NoError < 0 || e.TreeParity < 0 || e.Divergences < 0 || e.MaxCases < 0 {
		return fmt.Errorf("invalid parity floor for %q: negative metric in %+v", name, e)
	}
	if e.NoError > e.Eligible {
		return fmt.Errorf("invalid parity floor for %q: no_error %d exceeds eligible %d", name, e.NoError, e.Eligible)
	}
	if e.TreeParity > e.NoError {
		return fmt.Errorf("invalid parity floor for %q: tree_parity %d exceeds no_error %d", name, e.TreeParity, e.NoError)
	}
	if e.MaxCases != 0 && e.MaxCases < e.Eligible {
		return fmt.Errorf("invalid parity floor for %q: max_cases %d is below eligible %d", name, e.MaxCases, e.Eligible)
	}
	return nil
}

func validateGrammargenCGOFloorMap(metrics map[string]grammargenCGOFloorEntry) error {
	names := make([]string, 0, len(metrics))
	for name := range metrics {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := validateGrammargenCGOFloorEntry(name, metrics[name]); err != nil {
			return err
		}
	}
	return nil
}

// requireGrammargenCGOFloor is the mandatory gate-mode lookup shared by the
// direct and ladder callers: a missing file, missing entry, or invalid entry
// is an unverified failure, never a pass by omission.
func requireGrammargenCGOFloor(floors grammargenCGOFloorFile, found bool, name string) (grammargenCGOFloorEntry, error) {
	if !found {
		return grammargenCGOFloorEntry{}, fmt.Errorf("required parity floor file is missing for %q", name)
	}
	entry, ok := floors.Metrics[name]
	if !ok {
		return grammargenCGOFloorEntry{}, fmt.Errorf("no approved parity floor entry for %q", name)
	}
	if err := validateGrammargenCGOFloorEntry(name, entry); err != nil {
		return grammargenCGOFloorEntry{}, err
	}
	return entry, nil
}

// grammargenCGOGateFloor resolves the direct gate's mandatory floor
// (FU-042): in gate mode a missing file, missing entry, or invalid entry
// is an error with enforce=false; a valid entry returns enforce=true. In
// ratchet-update mode it never enforces and never errors.
func grammargenCGOGateFloor(updateRatchet bool, floors grammargenCGOFloorFile, found bool, name string) (floor grammargenCGOFloorEntry, enforce bool, err error) {
	if updateRatchet {
		return grammargenCGOFloorEntry{}, false, nil
	}
	floor, err = requireGrammargenCGOFloor(floors, found, name)
	if err != nil {
		return grammargenCGOFloorEntry{}, false, err
	}
	return floor, true, nil
}

func parseLangFilter(raw string) map[string]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			out[name] = true
		}
	}
	return out
}

func grammargenCGOGenerateTimeoutOverride() (time.Duration, bool, error) {
	raw, ok := os.LookupEnv(grammargenCGOGenerateTimeoutEnv)
	if !ok {
		return 0, false, nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, fmt.Errorf("must be a positive Go duration when set")
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil {
		return 0, false, fmt.Errorf("invalid Go duration %q: %w", raw, err)
	}
	if timeout <= 0 {
		return 0, false, fmt.Errorf("must be positive, got %q", raw)
	}
	return timeout, true, nil
}

// envBool and envInt are defined in parity_breaker_test.go.

func defaultGrammargenCGOFloorsPath() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "cgo_harness/testdata/grammargen_cgo_parity_floors.json"
	}
	return filepath.Join(filepath.Dir(file), "testdata", "grammargen_cgo_parity_floors.json")
}

func loadGrammargenCGOFloors(path string) (grammargenCGOFloorFile, bool, error) {
	var out grammargenCGOFloorFile
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			out.Metrics = map[string]grammargenCGOFloorEntry{}
			return out, false, nil
		}
		return out, false, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, false, err
	}
	if out.Metrics == nil {
		out.Metrics = map[string]grammargenCGOFloorEntry{}
	}
	return out, true, nil
}

func mergeGrammargenCGOFloors(existing, observed map[string]grammargenCGOFloorEntry) map[string]grammargenCGOFloorEntry {
	merged := make(map[string]grammargenCGOFloorEntry, len(existing)+len(observed))
	for name, entry := range existing {
		merged[name] = entry
	}
	for name, cur := range observed {
		if prev, ok := merged[name]; ok {
			if cur.Eligible < prev.Eligible {
				cur.Eligible = prev.Eligible
			}
			if cur.NoError < prev.NoError {
				cur.NoError = prev.NoError
			}
			if cur.TreeParity < prev.TreeParity {
				cur.TreeParity = prev.TreeParity
			}
			if cur.Divergences > prev.Divergences {
				cur.Divergences = prev.Divergences
			}
			// Preserve the configured sample depth when a run omits it.
			if cur.MaxCases == 0 {
				cur.MaxCases = prev.MaxCases
			}
		}
		merged[name] = cur
	}
	return merged
}

// grammargenCGOFloorUpdateRequest describes one transactional floor update.
// Publication requires every requested target to have completed, no failure,
// a valid merged floor, and then a same-directory temp file plus rename.
type grammargenCGOFloorUpdateRequest struct {
	Path      string
	Existing  grammargenCGOFloorFile
	Observed  map[string]grammargenCGOFloorEntry
	Requested []string
	Completed []string
	Failed    bool
	Root      string
	MaxCases  int
	MaxBytes  int
}

func publishGrammargenCGOFloorUpdate(req grammargenCGOFloorUpdateRequest) error {
	if req.Failed {
		return fmt.Errorf("refusing to publish grammargen floors after a test failure")
	}
	if len(req.Observed) == 0 {
		return fmt.Errorf("refusing to publish grammargen floors with no observations")
	}
	if err := validateGrammargenCGOCompletion(req.Requested, req.Completed, true); err != nil {
		return err
	}
	reqSet := map[string]bool{}
	for _, name := range req.Requested {
		reqSet[name] = true
	}
	for name, entry := range req.Observed {
		if !reqSet[name] {
			return fmt.Errorf("observed floor for unrequested target %q", name)
		}
		if err := validateGrammargenCGOFloorEntry(name, entry); err != nil {
			return err
		}
		// FINDING-002: an observation below the existing floor's eligible
		// count is undersampled; merge must not restore the floor counts.
		if prev, ok := req.Existing.Metrics[name]; ok && entry.Eligible < prev.Eligible {
			return fmt.Errorf("undersampled observation for %q: eligible %d is below existing floor eligible %d (observed max_cases %d)", name, entry.Eligible, prev.Eligible, entry.MaxCases)
		}
	}
	for _, name := range req.Completed {
		if _, ok := req.Observed[name]; !ok {
			return fmt.Errorf("completed target %q has no observed floor entry", name)
		}
	}
	merged := mergeGrammargenCGOFloors(req.Existing.Metrics, req.Observed)
	if err := validateGrammargenCGOFloorMap(merged); err != nil {
		return err
	}
	totalElig := 0
	totalNoErr := 0
	totalParity := 0
	for _, entry := range merged {
		totalElig += entry.Eligible
		totalNoErr += entry.NoError
		totalParity += entry.TreeParity
	}
	out := grammargenCGOFloorFile{
		Version:      1,
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339),
		CorpusRoot:   req.Root,
		MaxCases:     req.MaxCases,
		MaxBytes:     req.MaxBytes,
		GrammarCount: len(merged),
		TotalElig:    totalElig,
		TotalNoErr:   totalNoErr,
		TotalParity:  totalParity,
		Metrics:      merged,
	}
	if sha := gitShortSHA(12); sha != "" {
		out.CommitSHA = sha
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal floors: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(req.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir for floors %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".grammargen-floors-*.tmp")
	if err != nil {
		return fmt.Errorf("create floor temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write floor temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod floor temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close floor temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, req.Path); err != nil {
		return fmt.Errorf("rename floor temp file %s to %s: %w", tmpPath, req.Path, err)
	}
	renamed = true
	return nil
}

func writeGrammargenCGOFloors(t *testing.T, path string, existing grammargenCGOFloorFile, observed map[string]grammargenCGOFloorEntry, root string, maxCases, maxBytes int) {
	t.Helper()
	names := make([]string, 0, len(observed))
	for name := range observed {
		names = append(names, name)
	}
	sort.Strings(names)
	req := grammargenCGOFloorUpdateRequest{
		Path:      path,
		Existing:  existing,
		Observed:  observed,
		Requested: names,
		Completed: names,
		Failed:    t.Failed(),
		Root:      root,
		MaxCases:  maxCases,
		MaxBytes:  maxBytes,
	}
	if err := publishGrammargenCGOFloorUpdate(req); err != nil {
		t.Fatalf("write floors: %v", err)
	}
	t.Logf("wrote floor file: %s", path)
}

func gitShortSHA(n int) string {
	if n <= 0 {
		n = 12
	}
	out, err := exec.Command("git", "rev-parse", fmt.Sprintf("--short=%d", n), "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func TestGrammargenParityThreeWayClassification(t *testing.T) {
	base := grammargenNodeSnapshot{
		Type:       "source_file",
		StartByte:  0,
		EndByte:    1,
		StartPoint: gotreesitter.Point{Row: 0, Column: 0},
		EndPoint:   gotreesitter.Point{Row: 0, Column: 1},
		IsNamed:    true,
		ChildCount: 0,
	}
	diffs := func(left, right grammargenNodeSnapshot) []string {
		ds := grammargenSnapshotDifferences(left, right, "root")
		out := make([]string, 0, len(ds))
		for _, d := range ds {
			out = append(out, d.String())
		}
		return out
	}
	mutate := func(fn func(*grammargenNodeSnapshot)) grammargenNodeSnapshot {
		cp := base
		fn(&cp)
		return cp
	}
	cases := []struct {
		name            string
		gen             grammargenNodeSnapshot
		blob            grammargenNodeSnapshot
		c               grammargenNodeSnapshot
		wantParity      int
		wantDiv         int
		wantAttribution string
	}{
		{name: "all three equal", gen: base, blob: base, c: base, wantParity: 1, wantDiv: 0, wantAttribution: grammargenCGOAttributionEqual},
		{name: "generated only divergence", gen: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 2 }), blob: base, c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "blob only divergence", gen: base, blob: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 9 }), c: base, wantParity: 1, wantDiv: 0, wantAttribution: grammargenCGOAttributionEqual},
		{name: "identical shared divergence", gen: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 2 }), blob: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 2 }), c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionSharedBlobDivergence},
		{name: "three different end bytes", gen: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 2 }), blob: mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 3 }), c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "field only generated", gen: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "left" }), blob: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "right" }), c: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "right" }), wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "field only shared", gen: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "left" }), blob: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "left" }), c: mutate(func(s *grammargenNodeSnapshot) { s.FieldName = "right" }), wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionSharedBlobDivergence},
		{name: "missing only", gen: mutate(func(s *grammargenNodeSnapshot) { s.IsMissing = true }), blob: base, c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "extra only", gen: mutate(func(s *grammargenNodeSnapshot) { s.IsExtra = true }), blob: base, c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "error flag only", gen: mutate(func(s *grammargenNodeSnapshot) { s.IsError = true; s.HasError = true }), blob: base, c: base, wantParity: 0, wantDiv: 2, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
		{name: "point only", gen: mutate(func(s *grammargenNodeSnapshot) { s.EndPoint.Column = 7 }), blob: base, c: base, wantParity: 0, wantDiv: 1, wantAttribution: grammargenCGOAttributionGeneratedDivergence},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			genVsC := diffs(tc.gen, tc.c)
			genVsBlob := diffs(tc.gen, tc.blob)
			blobVsC := diffs(tc.blob, tc.c)
			parity, div, attribution := grammargenCGOClassifyThreeWay(genVsC, genVsBlob, blobVsC)
			if parity != tc.wantParity || div != tc.wantDiv || attribution != tc.wantAttribution {
				t.Fatalf("classify(genVsC=%v genVsBlob=%v blobVsC=%v) = parity %d div %d attribution %q, want %d/%d/%q",
					genVsC, genVsBlob, blobVsC, parity, div, attribution, tc.wantParity, tc.wantDiv, tc.wantAttribution)
			}
		})
	}
	// Explicit regression: gen end byte 2 vs C end byte 1 must not earn
	// parity credit even when the blob ends at byte 3.
	gen := mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 2 })
	blob := mutate(func(s *grammargenNodeSnapshot) { s.EndByte = 3 })
	parity, div, _ := grammargenCGOClassifyThreeWay(diffs(gen, base), diffs(gen, blob), diffs(blob, base))
	if parity != 0 || div != 1 {
		t.Fatalf("byte2 vs byte1 with blob byte3: parity=%d div=%d, want 0/1", parity, div)
	}
}
